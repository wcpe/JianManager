package router

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/wcpe/JianManager/internal/platform/managedsvc"
)

// localEnrollment is a short-lived, owner-only handoff. The web client never
// receives the credential and cannot select a destination, binary or command.
type localEnrollment struct {
	ID       uint   `json:"id"`
	Deadline int64  `json:"deadline"`
	Token    string `json:"token"`
}
type enrollmentSlot struct{ mu sync.Mutex }

func (l *LANSetup) enrollmentPath() string { return filepath.Join(l.EtcDir, "local-enroll.json") }
func (l *LANSetup) pending() (localEnrollment, error) {
	var e localEnrollment
	file := l.enrollmentPath()
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return e, nil
	}
	if err != nil || !info.Mode().IsRegular() || !managedsvc.PrivateInput(file, info) || info.Size() > 1024 {
		return e, errors.New("unsafe enrollment file")
	}
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return e, nil
	}
	if err != nil || json.Unmarshal(raw, &e) != nil || e.ID == 0 || e.Token == "" {
		return e, errors.New("invalid enrollment file")
	}
	return e, nil
}
func (l *LANSetup) handoff(e localEnrollment) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(l.EtcDir, ".local-enroll-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errors.New("could not write enrollment")
	}
	return os.Rename(f.Name(), l.enrollmentPath())
}

// A consumed, expired or revoked token must not keep the setup page locked.
func (l *LANSetup) outstanding(s *Services) (localEnrollment, error) {
	e, err := l.pending()
	if err != nil || e.ID == 0 {
		return e, err
	}
	rows, err := s.EnrollToken.List()
	if err != nil {
		return localEnrollment{}, err
	}
	for _, row := range rows {
		if row.ID == e.ID && row.NodeName == l.Worker && !row.Revoked && !row.Used && time.Now().Before(row.ExpiresAt) {
			return e, nil
		}
	}
	_ = os.Remove(l.enrollmentPath())
	return localEnrollment{}, nil
}
func registerLocalEnrollment(group *gin.RouterGroup, s *Services) {
	l := s.SetupLAN
	group.POST("/worker", func(c *gin.Context) {
		if l.EtcDir == "" || s.EnrollToken == nil || s.Node == nil {
			c.AbortWithStatus(503)
			return
		}
		var in struct {
			Action string `json:"action"`
			ID     uint   `json:"id"`
		}
		if !decodeWorkspaceJSON(c, &in) {
			c.AbortWithStatus(400)
			return
		}
		l.slot.mu.Lock()
		defer l.slot.mu.Unlock()
		existing, e := l.outstanding(s)
		if e != nil {
			c.AbortWithStatus(503)
			return
		}
		if in.Action == "revoke" && existing.ID != 0 && in.ID == existing.ID {
			if s.EnrollToken.Revoke(in.ID) != nil {
				c.AbortWithStatus(503)
				return
			}
			_ = os.Remove(l.enrollmentPath())
			s.Audit.RecordSafe(currentUserID(c), "setup.worker.revoke", "node", strconv.FormatUint(uint64(in.ID), 10), "{}", c.ClientIP())
			c.JSON(200, gin.H{"pending": false})
			return
		}
		if in.Action != "authorize" || existing.ID != 0 || in.ID != 0 {
			c.AbortWithStatus(409)
			return
		}
		nodes, err := s.Node.List()
		if err != nil {
			c.AbortWithStatus(503)
			return
		}
		for _, n := range nodes {
			if n.Name == l.Worker {
				c.AbortWithStatus(409)
				return
			}
		}
		issued, token, err := s.EnrollToken.Issue(l.Worker, 15, currentUserID(c))
		if err != nil {
			c.AbortWithStatus(503)
			return
		}
		if err = l.handoff(localEnrollment{issued.ID, issued.ExpiresAt.Unix(), token}); err != nil {
			_ = s.EnrollToken.Revoke(issued.ID)
			c.AbortWithStatus(503)
			return
		}
		time.AfterFunc(time.Until(issued.ExpiresAt), func() {
			l.slot.mu.Lock()
			defer l.slot.mu.Unlock()
			if cur, e := l.pending(); e == nil && cur.ID == issued.ID {
				_ = os.Remove(l.enrollmentPath())
			}
		})
		s.Audit.RecordSafe(currentUserID(c), "setup.worker.authorize", "node", strconv.FormatUint(uint64(issued.ID), 10), "{}", c.ClientIP())
		c.JSON(http.StatusCreated, gin.H{"pending": true, "expiresAt": issued.ExpiresAt})
	})
}

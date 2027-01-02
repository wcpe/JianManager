package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	DevelopmentPlane = "development"
	ProductionPlane  = "production"
)

var ErrPlaneMismatch = errors.New("面板身份、实例环境或传输设置不匹配")
var ErrTestProof = errors.New("缺少可信的测试验收回执，或回执已失效")

type Deployment struct {
	simulations  map[string]struct{}
	Role         string `json:"role"`
	PublicKey    string `json:"publicKey,omitempty"`
	Trusted      bool   `json:"trusted"`
	SecureWorker bool   `json:"secureWorker"`
	private      ed25519.PrivateKey
	verifier     ed25519.PublicKey
}

func PlaneRole(configured string, dev, secure bool) (string, error) {
	// A legacy installer may omit both the role and TLS. Neither enabling TLS
	// nor disabling debug features should silently assign production authority.
	if configured == "" {
		configured = DevelopmentPlane
	}
	if configured != DevelopmentPlane && configured != ProductionPlane || configured == ProductionPlane && (dev || !secure) {
		return "", ErrPlaneMismatch
	}
	return configured, nil
}

// A random installation identity is held in a private file; only its digest is in SQL.
// No private signing or login key is sent to nodes or exported in a test receipt.
func PinDeployment(db *gorm.DB, role, filename, trusted string, secure bool, simulated ...string) (*Deployment, error) {
	if _, e := PlaneRole(role, false, secure); e != nil || role == "" {
		return nil, ErrPlaneMismatch
	}
	d := &Deployment{Role: role, SecureWorker: secure, simulations: make(map[string]struct{}, len(simulated))}
	for _, id := range simulated {
		u, err := uuid.Parse(id)
		if role != DevelopmentPlane || err != nil || u == uuid.Nil || u.String() != id {
			return nil, ErrPlaneMismatch
		}
		if _, exists := d.simulations[id]; exists {
			return nil, ErrPlaneMismatch
		}
		d.simulations[id] = struct{}{}
	}
	if trusted != "" {
		pub, e := base64.StdEncoding.Strict().DecodeString(trusted)
		if role != ProductionPlane || e != nil || len(pub) != ed25519.PublicKeySize {
			return nil, ErrPlaneMismatch
		}
		d.verifier = pub
		d.Trusted = true
	}
	var pin model.DeploymentPin
	e := db.Where("id = 1").Take(&pin).Error
	empty := errors.Is(e, gorm.ErrRecordNotFound)
	if e != nil && !empty {
		return nil, e
	}
	if !empty && pin.Role != role {
		return nil, ErrPlaneMismatch
	}
	matched := 0
	if db.Migrator().HasTable(&model.Instance{}) {
		var instances []model.Instance
		// 已删除的实例不再授权，也不能让原本有效的安装在下一次重启时失效。
		q := db.Select("uuid,tags,deleted_at")
		if len(simulated) > 0 {
			q = q.Unscoped().Where("deleted_at IS NULL OR uuid IN ?", simulated)
		}
		if err := q.Find(&instances).Error; err != nil {
			return nil, err
		}
		for j := range instances {
			if d.simulated(&instances[j]) {
				matched++
			}
			if !instances[j].DeletedAt.Valid && !d.accepts(&instances[j]) {
				return nil, ErrPlaneMismatch
			}
		}
	}
	if matched != len(d.simulations) {
		return nil, ErrPlaneMismatch
	}
	info, e := os.Lstat(filename)
	if errors.Is(e, os.ErrNotExist) && empty {
		raw := make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(raw); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, ErrPlaneMismatch
		}
		_, err = f.Write(append([]byte(role+"\n"), raw...))
		syncErr := f.Sync()
		closeErr := f.Close()
		if err != nil || syncErr != nil || closeErr != nil {
			return nil, ErrPlaneMismatch
		}
		info, e = os.Lstat(filename)
	}
	if e != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) || info.Size() != int64(ed25519.SeedSize+len(role)+1) {
		return nil, ErrPlaneMismatch
	}
	seed, e := os.ReadFile(filename)
	if e != nil || len(seed) != ed25519.SeedSize+len(role)+1 || string(seed[:len(role)+1]) != role+"\n" {
		return nil, ErrPlaneMismatch
	}
	seed = seed[len(role)+1:]
	ident := gitops.ManifestDigest(seed)
	if empty {
		next := model.DeploymentPin{ID: 1, Role: role, Identity: ident}
		if e = db.Clauses(clause.OnConflict{DoNothing: true}).Create(&next).Error; e != nil {
			return nil, e
		}
		if db.First(&pin, 1).Error != nil {
			return nil, ErrPlaneMismatch
		}
	}
	if pin.Role != role || pin.Identity != ident {
		return nil, ErrPlaneMismatch
	}
	if role == DevelopmentPlane {
		d.private = ed25519.NewKeyFromSeed(seed)
		d.PublicKey = base64.StdEncoding.EncodeToString(d.private.Public().(ed25519.PublicKey))
	}
	return d, nil
}

func (d *Deployment) permits(env string) bool {
	return d == nil || d.Role == DevelopmentPlane && (env == "test" || env == "dev" || env == "staging") || d.Role == ProductionPlane && env == "prod"
}
func (s *ReleaseDesk) WithDeployment(d *Deployment) *ReleaseDesk { s.plane = d; return s }

type evidenceItem struct {
	Path     string   `json:"path"`
	Digest   string   `json:"digest"`
	Addition bool     `json:"addition,omitempty"`
	Jar      *DeskJar `json:"jar,omitempty"`
}
type proofClaims struct {
	Stage      string             `json:"stage,omitempty"`
	Format     string             `json:"format"`
	Commit     string             `json:"commit"`
	Role       model.InstanceRole `json:"role"`
	Digest     string             `json:"digest"`
	Generation string             `json:"generation"`
	Verified   int64              `json:"verified"`
	Files      []evidenceItem     `json:"files"`
}
type TestProof struct {
	Claims    proofClaims `json:"claims"`
	Signature []byte      `json:"signature"`
}

func proofBytes(c proofClaims) []byte { b, _ := json.Marshal(c); return b }

func (s *ReleaseDesk) ExportProof(ctx context.Context, actor, id uint) (TestProof, error) {
	var p TestProof
	row, err := s.Detail(ctx, actor, id)
	if err != nil || row.OwnerID != actor || !(row.Environment == "test" && row.Kind == "test" || row.Environment == "staging" && row.Kind == "promote" && row.ReviewerID != 0 && (row.ReviewerID != actor || s.maySelfReview(actor, row.InstanceID))) || row.State != "verified" || row.VerifiedAt == nil || time.Since(*row.VerifiedAt) >= 7*24*time.Hour || time.Until(*row.VerifiedAt) > 0 || !validSum(row.Receipt) || len(row.Commit) != 40 || len(row.Files) == 0 || s.plane == nil || s.plane.Role != DevelopmentPlane || len(s.plane.private) != ed25519.PrivateKeySize {
		return p, ErrTestProof
	}
	var undone int64
	if s.db.WithContext(ctx).Model(&model.ReleaseOperation{}).Where("parent_id=? AND kind=? AND state IN ?", row.ID, "rollback", []string{"running", "verified", "pending_restart"}).Count(&undone).Error != nil || undone != 0 {
		return p, ErrTestProof
	}
	if row.WaveID != 0 {
		wave, err := s.Wave(ctx, actor, row.WaveID)
		if err != nil || wave.Position != len(wave.Orders) || wave.State != "verified" {
			return p, ErrTestProof
		}
		for _, member := range wave.Orders {
			if member.State != "verified" || member.Commit != row.Commit || !validSum(member.Receipt) {
				return p, ErrTestProof
			}
		}
	}
	var meta deskPlan
	if json.Unmarshal([]byte(row.Plan), &meta) != nil || row.Receipt == meta.Generation {
		return p, ErrTestProof
	}
	c := proofClaims{Format: "jm-test-receipt-v1", Commit: row.Commit, Role: meta.Role, Digest: row.Digest, Generation: row.Receipt, Verified: row.VerifiedAt.Unix()}
	if row.Environment == "staging" {
		if meta.Proof == nil || meta.Proof.Claims.Stage != "" || meta.Proof.Claims.Format != "jm-test-receipt-v1" || meta.Proof.Claims.Commit != row.Commit || len(meta.Source) != 40 || !ed25519.Verify(s.plane.private.Public().(ed25519.PublicKey), proofBytes(meta.Proof.Claims), meta.Proof.Signature) {
			return p, ErrTestProof
		}
		c.Stage = "staging"
		c.Format = "jm-staging-receipt-v1"
		c.Commit = meta.Source
	}
	for _, f := range row.Files {
		item := evidenceItem{Path: f.Path, Digest: f.After.SHA256, Jar: f.After.Jar, Addition: f.Before.Missing}
		if item.Jar == nil && !item.Addition {
			item.Digest = gitopsconfig.PromotionDigest(f.Path, f.Before.Text, f.After.Text)
		}
		if !validSum(item.Digest) || f.After.Missing {
			return p, ErrTestProof
		}
		c.Files = append(c.Files, item)
	}
	p.Claims = c
	p.Signature = ed25519.Sign(s.plane.private, proofBytes(c))
	return p, nil
}

func (d *Deployment) verify(p *TestProof, i *model.Instance, now time.Time) ([]deskFile, error) {
	if p == nil || d == nil || i == nil {
		return nil, ErrTestProof
	}
	env := deskEnvironment(i)
	pub := d.verifier
	isTest := p.Claims.Format == "jm-test-receipt-v1" && p.Claims.Stage == ""
	isStage := p.Claims.Format == "jm-staging-receipt-v1" && p.Claims.Stage == "staging"
	if d.Role == DevelopmentPlane && env == "staging" && isTest && len(d.private) == ed25519.PrivateKeySize {
		pub = d.private.Public().(ed25519.PublicKey)
	} else if d.Role != ProductionPlane || env != "prod" || !d.SecureWorker || !isStage {
		return nil, ErrTestProof
	}
	if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, proofBytes(p.Claims), p.Signature) {
		return nil, ErrTestProof
	}
	c := p.Claims
	if c.Role != i.Role || len(c.Commit) != 40 || strings.Trim(c.Commit, "0123456789abcdef") != "" || !validSum(c.Digest) || !validSum(c.Generation) || len(c.Files) == 0 || len(c.Files) > maxDeskEntries || now.Unix() < c.Verified || c.Verified <= now.Add(-7*24*time.Hour).Unix() {
		return nil, ErrTestProof
	}
	files := []deskFile{}
	for _, row := range c.Files {
		if !deskAllowed(i, row.Path) || !validSum(row.Digest) || slices.ContainsFunc(files, func(f deskFile) bool { return strings.EqualFold(f.Path, row.Path) }) || (row.Jar != nil) != strings.HasSuffix(row.Path, ".jar") || row.Jar != nil && (row.Jar.SHA256 != row.Digest) {
			return nil, ErrTestProof
		}
		files = append(files, deskFile{Path: row.Path, Before: deskValue{Missing: row.Addition}, After: deskValue{SHA256: row.Digest, Jar: row.Jar}})
	}
	return files, nil
}

func (s *ReleaseDesk) Deployment() *Deployment { return s.plane }

// Explicit environment markers on legacy instances must also agree. Unassigned
// instances can still be imported offline and bound by an administrator.
func (d *Deployment) accepts(i *model.Instance) bool {
	if d == nil {
		return true
	}
	l := classifyTarget(i)
	if l.conflict {
		return false
	}
	switch d.Role {
	case DevelopmentPlane:
		if _, pinned := d.simulations[i.UUID]; pinned {
			return d.simulated(i)
		}
		return !l.production
	case ProductionPlane:
		for _, v := range []string{l.environment, l.namespace, l.alias} {
			if v != "" && v != "prod" && v != "production" {
				return false
			}
		}
		return true
	}
	return false
}
func (s *AuthzService) SetDeployment(d *Deployment)    { s.deployment = d }
func (s *InstanceService) SetDeployment(d *Deployment) { s.deployment = d }
func (s *AuthzService) deploymentAccess(id uint) (bool, error) {
	if s.deployment == nil {
		return true, nil
	}
	var i model.Instance
	if err := s.db.Select("uuid,tags").First(&i, id).Error; err != nil {
		return false, err
	}
	return s.deployment.accepts(&i), nil
}

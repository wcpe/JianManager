package router

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/wcpe/JianManager/internal/controlplane/service"
	pb "github.com/wcpe/JianManager/proto/botgamepb"
)

// BotGameHandler 只接受经授权、显式指定的 Bot。测试计划不允许指定节点和底层连接。
type BotGameHandler struct {
	game  *service.BotGameService
	auth  *service.AuthzService
	audit *service.AuditService
}

func (h *BotGameHandler) register(group *gin.RouterGroup) {
	bots := group.Group("/bots/:id")
	bots.GET("/game", h.snapshot)
	bots.POST("/game/actions", h.action)
	bots.GET("/automation", h.report)
	bots.POST("/automation", h.start)
	bots.POST("/automation/:runId/cancel", h.cancel)
}
func (h *BotGameHandler) authorized(c *gin.Context) (uint, bool) {
	id, err := parseID(c)
	if err != nil {
		return 0, false
	}
	if !requireNodes(c, "bot.manage") {
		return 0, false
	}
	allowed, e := h.auth.CanManageBot(getAccess(c), id)
	if e != nil || !allowed {
		c.JSON(404, gin.H{"error": "NOT_FOUND", "message": "未找到 Bot"})
		return 0, false
	}
	return id, true
}

func gameError(c *gin.Context, err error) {
	code, key := http.StatusConflict, "BOT_GAME_REJECTED"
	switch {
	case errors.Is(err, service.ErrGameInvalid):
		code, key = 400, "INVALID_REQUEST"
	case errors.Is(err, service.ErrBotFleetManaged):
		key = service.BotFleetManagedErrorCode
	case errors.Is(err, service.ErrGameBusy):
		key = "BOT_BUSY"
	case errors.Is(err, service.ErrGameUnavailable):
		code, key = 501, "BOT_GAME_UNAVAILABLE"
	case errors.Is(err, service.ErrBotNotFound), errors.Is(err, service.ErrGameMissing):
		code, key = 404, "NOT_FOUND"
	case errors.Is(err, context.DeadlineExceeded):
		code, key = 504, "BOT_GAME_TIMEOUT"
	}
	c.JSON(code, gin.H{"error": key, "message": err.Error()})
}

func gameJSON(c *gin.Context, v proto.Message) {
	data, err := (protojson.MarshalOptions{EmitUnpopulated: true}).Marshal(v)
	if err != nil {
		c.JSON(500, gin.H{"error": "ENCODE_ERROR"})
		return
	}
	c.Data(200, "application/json", data)
}
func (h *BotGameHandler) snapshot(c *gin.Context) {
	id, ok := h.authorized(c)
	if !ok {
		return
	}
	s, err := h.game.Snapshot(c.Request.Context(), id)
	if err != nil {
		gameError(c, err)
		return
	}
	gameJSON(c, s)
}

func (h *BotGameHandler) log(c *gin.Context, id uint, action string, detail string, err error) {
	if h.audit != nil {
		h.audit.RecordResultSafe(getUserID(c), action, "bot", strconv.FormatUint(uint64(id), 10), detail, c.ClientIP(), err == nil, "")
	}
}

func (h *BotGameHandler) action(c *gin.Context) {
	id, ok := h.authorized(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	raw, err := c.GetRawData()
	var a pb.GameAction
	if err != nil || protojson.Unmarshal(raw, &a) != nil || a.BotId != "" {
		gameError(c, service.ErrGameInvalid)
		return
	}
	receipt, err := h.game.Act(c.Request.Context(), id, &a)
	// 定向行走和视角以连续输入发送，不在审计库按帧写入。
	if a.Action != "move_to" && a.Action != "look" && a.Action != "stop" {
		meta, _ := json.Marshal(struct {
			Action string `json:"action"`
		}{a.Action})
		h.log(c, id, "bot.game.action", string(meta), err)
	}
	if err != nil {
		gameError(c, err)
		return
	}
	gameJSON(c, receipt)
}

func (h *BotGameHandler) start(c *gin.Context) {
	id, ok := h.authorized(c)
	if !ok {
		return
	}
	var body struct {
		Steps []struct {
			service.BotTestStep
			Params json.RawMessage `json:"params"`
		} `json:"steps"`
		Cleanup bool `json:"cleanup"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 65536)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || decoder.Decode(new(any)) != io.EOF {
		gameError(c, service.ErrGameInvalid)
		return
	}
	steps := make([]service.BotTestStep, 0, len(body.Steps))
	for _, input := range body.Steps {
		step := input.BotTestStep
		if len(input.Params) > 0 {
			a := &pb.GameAction{}
			if protojson.Unmarshal(input.Params, a) != nil || a.BotId != "" || a.Connection != "" || a.SpawnRound != 0 {
				gameError(c, service.ErrGameInvalid)
				return
			}
			step.Action = a
		}
		steps = append(steps, step)
	}
	report, err := h.game.StartTest(id, getAccess(c), steps, body.Cleanup)
	h.log(c, id, "bot.automation.start", report.ID, err)
	if err != nil {
		gameError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, report)
}

func (h *BotGameHandler) report(c *gin.Context) {
	id, ok := h.authorized(c)
	if !ok {
		return
	}
	report, exists := h.game.Report(id)
	if !exists {
		c.JSON(200, gin.H{"state": "idle", "steps": []any{}})
		return
	}
	c.JSON(200, report)
}

func (h *BotGameHandler) cancel(c *gin.Context) {
	id, ok := h.authorized(c)
	if !ok {
		return
	}
	runID := c.Param("runId")
	err := h.game.CancelTest(id, runID)
	h.log(c, id, "bot.automation.cancel", runID, err)
	if err != nil {
		gameError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"message": "已请求取消"})
}

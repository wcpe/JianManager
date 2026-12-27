package router

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
)

// 客户端省略筛选与提交空值不是同一件事，非法筛选不能退化为查询全部。
func importQuery(c *gin.Context, allowed ...string) (url.Values, bool) {
	if c.Request.Body != nil {
		var b [1]byte
		if _, err := io.ReadFull(c.Request.Body, b[:]); err != io.EOF {
			return nil, false
		}
	}
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		return nil, false
	}
	for key, values := range q {
		if !slices.Contains(allowed, key) || len(values) != 1 || values[0] == "" {
			return nil, false
		}
	}
	return q, true
}

func importUint(raw string) (uint, bool) {
	n, err := strconv.ParseUint(raw, 10, 32)
	return uint(n), err == nil && n > 0 && strconv.FormatUint(n, 10) == raw
}

func validCollectionID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && id.String() == raw
}

func validImportEnvironment(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= 128 && strings.IndexFunc(s, unicode.IsControl) < 0 && strings.TrimSpace(s) == s
}

func validImportIDs(ids []uint) bool {
	seen := make(map[uint]bool, len(ids))
	for _, id := range ids {
		if id == 0 || id > math.MaxUint32 || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func decodeImportJSON(c *gin.Context, fields map[string]any) bool {
	if c.Request.URL.RawQuery != "" || c.ContentType() != "application/json" || c.Request.Body == nil {
		return false
	}
	return decodeImportObject(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20), fields)
}

// 精确匹配字段名。每个字段只能消费一次；剩余键用于识别未提供的字段。
func decodeImportObject(r io.Reader, fields map[string]any) bool {
	d := json.NewDecoder(r)
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] == nil {
			return false
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil || !utf8.Valid(raw) || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	tok, err := d.Token()
	return err == nil && tok == json.Delim('}') && d.Decode(new(json.RawMessage)) == io.EOF
}

func importSelections(raw []json.RawMessage) ([]gitops.ImportSelection, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	out := make([]gitops.ImportSelection, len(raw))
	seen := make(map[uint]bool, len(raw))
	for i, item := range raw {
		entry := &out[i]
		fields := map[string]any{"entryId": &entry.EntryID, "selected": &entry.Selected}
		if !decodeImportObject(bytes.NewReader(item), fields) || len(fields) != 0 || entry.EntryID == 0 || entry.EntryID > math.MaxUint32 || seen[entry.EntryID] {
			return nil, false
		}
		seen[entry.EntryID] = true
	}
	return out, true
}

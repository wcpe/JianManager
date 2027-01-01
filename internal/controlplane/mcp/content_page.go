package mcp

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Cursors live for the process lifetime. A new source revision, filter, path,
// instance or identity starts a fresh read. Reauthorize every page.
var pageKey = func() []byte { k := make([]byte, 32); rand.Read(k); return k }()
var personalText = regexp.MustCompile(`(?i)(?:\b[0-9]{1,3}(?:\.[0-9]{1,3}){3}\b|[\w.-]+@[\w.-]+\.[a-z]+|(?:^|[\s="'\x60])(?:[/\\]|[a-z]:[/\\])[^\s"']+|(?:jmat_|jmet_)\w+)`)

type contentPage struct {
	Content   string    `json:"content"`
	Revision  string    `json:"revision"`
	Collected time.Time `json:"collectedAt"`
	Next      string    `json:"nextCursor,omitempty"`
	Redacted  bool      `json:"redacted"`
	Complete  bool      `json:"complete"`
	Filtered  bool      `json:"filtered"`
	Offset    int       `json:"offset"`
	Total     int       `json:"totalBytes"`
}

func restrictedContentPath(path string) bool {
	if isMCPSensitiveKey(path) {
		return true
	}
	for _, part := range strings.FieldsFunc(strings.ToLower(path), func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".env" || strings.HasPrefix(part, ".env.") || part == ".ssh" || strings.HasPrefix(part, "id_rsa") || strings.HasPrefix(part, "id_ed25519") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") || strings.HasSuffix(part, ".p12") {
			return true
		}
	}
	return false
}
func maskFileText(s string) string {
	return personalText.ReplaceAllString(redactDocument(s), mcpRedactedValue)
}
func pageContent(scope, path string, content []byte, filter, cursor string, limit int) ToolResult {
	if len(content) > 4<<20 || !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 || restrictedContentPath(path) || len(filter) > 120 || strings.ContainsAny(filter, "\r\n") || len(cursor) > 160 || limit < 4 || limit > 64<<10 {
		return toolErr("TEXT_UNAVAILABLE")
	}
	mac := hmac.New(sha256.New, pageKey)
	fmt.Fprintf(mac, "%q/%q/%q/", scope, path, filter)
	mac.Write(content)
	revision := hex.EncodeToString(mac.Sum(nil))
	off := 0
	if cursor != "" {
		raw, sig, ok := strings.Cut(cursor, ".")
		n, err := strconv.Atoi(raw)
		if !ok || err != nil || n <= 0 || !hmac.Equal([]byte(pageSignature(revision, n)), []byte(sig)) {
			return toolErr("PAGE_CHANGED")
		}
		off = n
	}
	// Always mask the whole source before matching or cutting UTF-8. A secret
	// spanning lines or pages must never be rendered as a fragment.
	safe := maskFileText(string(content))
	masked := safe != string(content)
	if filter != "" {
		var matches strings.Builder
		for line := range strings.SplitAfterSeq(safe, "\n") {
			if strings.Contains(line, filter) {
				matches.WriteString(line)
			}
		}
		safe = matches.String()
	}
	if off > len(safe) || off > 0 && (off == len(safe) || !utf8.RuneStart(safe[off])) {
		return toolErr("PAGE_CHANGED")
	}
	end := min(off+limit, len(safe))
	for end < len(safe) && !utf8.RuneStart(safe[end]) {
		end--
	}
	page := contentPage{Content: safe[off:end], Revision: revision, Collected: time.Now().UTC(), Redacted: masked, Complete: end == len(safe), Filtered: filter != "", Offset: off, Total: len(safe)}
	if !page.Complete {
		page.Next = strconv.Itoa(end) + "." + pageSignature(revision, end)
	}
	return toolOK(page)
}

func pageSignature(rev string, n int) string {
	mac := hmac.New(sha256.New, pageKey)
	fmt.Fprintf(mac, "%s:%d", rev, n)
	return hex.EncodeToString(mac.Sum(nil))
}

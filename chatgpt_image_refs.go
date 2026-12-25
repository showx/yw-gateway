package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type imageRefRequest struct {
	Thread, Turn string
	Count        int
}

// The client submits thread/turn identifiers on both requests. These identify
// the turn, never the employee. Bind references to the authenticated key and
// resolved account as well, including when a channel is reauthorized in place.
type imageRefKey struct {
	employee, key, channel       uint64
	profile, model, thread, turn string
}

func imageKey(p *Principal, route Route, thread, turn string) (imageRefKey, bool) {
	if thread == "" || turn == "" || len(thread) > 256 || len(turn) > 256 || p.KeyID == 0 || route.ChatProfile == "" {
		return imageRefKey{}, false
	}
	return imageRefKey{p.EmployeeID, p.KeyID, route.ChannelID, route.ChatProfile, route.Name, thread, turn}, true
}

const imageCacheLimit = 128 << 20
const imageRefTTL = 5 * time.Minute

type imageRefEntry struct {
	images []string
	size   int
	until  time.Time
}

type imageRefCache struct {
	mu      sync.Mutex
	used    int
	entries map[imageRefKey]imageRefEntry
	expiry  *time.Timer
}

func (m *imageRefCache) remove(key imageRefKey) {
	m.used -= m.entries[key].size
	delete(m.entries, key)
}

func (m *imageRefCache) expire() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	next := now.Add(imageRefTTL)
	for k, v := range m.entries {
		if !now.Before(v.until) {
			m.remove(k)
		} else if v.until.Before(next) {
			next = v.until
		}
	}
	m.expiry = nil
	if len(m.entries) > 0 {
		m.expiry = time.AfterFunc(time.Until(next), m.expire)
	}
}

// Only inline images already supplied to this turn can be referenced. Retain
// no local paths, URLs, text, credentials, tool schemas or raw request buffers.
func (m *imageRefCache) remember(p *Principal, route Route, r *relayRequest) {
	if r.path != "/responses" || len(r.fields["client_metadata"]) == 0 {
		return
	}
	var md struct {
		Thread string `json:"thread_id"`
		Turn   string `json:"turn_id"`
	}
	if json.Unmarshal(r.fields["client_metadata"], &md) != nil {
		return
	}
	key, ok := imageKey(p, route, md.Thread, md.Turn)
	if !ok {
		return
	}
	input := r.fields["input"]
	if !bytes.Contains(input, []byte(`"input_image"`)) {
		return
	}
	// The tool can be deferred, so its namespace may occur in the developer
	// context or additional_tools instead of the initial tool catalog.
	name := []byte("mcp__yw_gateway")
	if !bytes.Contains(r.fields["tools"], name) && !bytes.Contains(input, name) && !bytes.Contains(r.fields["instructions"], name) {
		return
	}
	var images []string
	type message struct {
		Type, Role      string
		Content, Output json.RawMessage
	}
	type part struct {
		Type string
		URL  string `json:"image_url"`
	}
	size := 0
	for _, item := range transcriptList[message](input) {
		var parts json.RawMessage
		switch {
		case item.Role == "user" && (item.Type == "" || item.Type == "message"):
			parts = item.Content
		case item.Type == "function_call_output" || item.Type == "custom_tool_call_output":
			parts = item.Output
		default:
			continue
		}
		if !bytes.Contains(parts, []byte(`"input_image"`)) {
			continue
		}
		for _, v := range transcriptList[part](parts) {
			if v.Type != "input_image" || !strings.HasPrefix(v.URL, "data:image/") || len(v.URL) > imageCacheLimit {
				continue
			}
			size += len(v.URL)
			images = append(images, v.URL)
			for len(images) > 16 || size > imageCacheLimit {
				size -= len(images[0])
				images[0] = ""
				images = images[1:]
			}
		}
	}
	if len(images) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries == nil {
		m.entries = make(map[imageRefKey]imageRefEntry)
	}
	m.remove(key)
	for m.used+size > imageCacheLimit || len(m.entries) >= 512 {
		var oldest imageRefKey
		var earliest time.Time
		for k, v := range m.entries {
			if earliest.IsZero() || v.until.Before(earliest) {
				oldest, earliest = k, v.until
			}
		}
		m.remove(oldest)
	}
	m.entries[key] = imageRefEntry{images: images, size: size, until: time.Now().Add(imageRefTTL)}
	m.used += size
	if m.expiry == nil {
		m.expiry = time.AfterFunc(imageRefTTL, m.expire)
	}
}

func (m *imageRefCache) attach(p *Principal, route Route, ref imageRefRequest, fields map[string]json.RawMessage) ([]byte, bool) {
	key, ok := imageKey(p, route, ref.Thread, ref.Turn)
	if !ok || ref.Count < 1 || ref.Count > 16 {
		return nil, false
	}
	m.mu.Lock()
	entry, found := m.entries[key]
	m.mu.Unlock()
	if !found || !time.Now().Before(entry.until) || len(entry.images) < ref.Count {
		return nil, false
	}
	images := make([]gin.H, 0, ref.Count)
	for _, url := range entry.images[len(entry.images)-ref.Count:] {
		if !inlineImage(url) {
			return nil, false
		}
		images = append(images, gin.H{"image_url": url})
	}
	fields["images"], _ = json.Marshal(images)
	body, err := json.Marshal(fields)
	return body, err == nil
}

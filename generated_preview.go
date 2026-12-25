package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	previewTTL        = 10 * time.Minute
	previewMaxCount   = 128
	previewMaxBytes   = 128 << 20
	thumbnailMaxBytes = 48 << 10
)

// Codex can render a data URL inside a message without fetching an HTTP
// resource. Keep the original bytes separate so the download is lossless.
type deliveredImage struct {
	url, thumbnail string
}

func thumbnailURI(data []byte, mime string) string {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > (20<<20)/cfg.Height {
		return ""
	}
	longest := max(cfg.Width, cfg.Height)
	if len(data) <= thumbnailMaxBytes && longest <= 768 {
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return ""
	}
	for _, edge := range []int{768, 512, 320, 192} {
		scale := min(edge, longest)
		w, h := max(1, (scale*cfg.Width+longest/2)/longest), max(1, (scale*cfg.Height+longest/2)/longest)
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
		var buf bytes.Buffer
		if jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 82}) == nil && buf.Len() <= thumbnailMaxBytes {
			return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
		}
	}
	return ""
}

type generatedPreview struct {
	key, mime string
	data      []byte
	until     time.Time
}

// Entries are ordered by expiry. Keep only the image and a digest binding the
// random ticket to the original peer and gateway, never the request or its key.
type generatedPreviews struct {
	mu      sync.Mutex
	entries []generatedPreview
	used    int
	timer   *time.Timer
}

func (g *generatedPreviews) dropFirst() {
	g.used -= len(g.entries[0].data)
	g.entries[0] = generatedPreview{}
	g.entries = g.entries[1:]
}

func (g *generatedPreviews) expire() {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	for len(g.entries) > 0 && !now.Before(g.entries[0].until) {
		g.dropFirst()
	}
	g.timer = nil
	if len(g.entries) > 0 {
		g.timer = time.AfterFunc(time.Until(g.entries[0].until), g.expire)
	}
}

func previewScope(req *http.Request) (origin, scope string) {
	if req == nil || req.URL == nil || req.Host == "" {
		return "", ""
	}
	scheme, defaultPort := "http", "80"
	if req.TLS != nil {
		scheme, defaultPort = "https", "443"
	}
	// Normalize omitted ports, including bracketed IPv6. Validate the full
	// authority before putting it in a link that will be opened in a browser.
	r := *req
	if _, _, err := net.SplitHostPort(r.Host); err != nil {
		r.Host += ":" + defaultPort
	}
	host, port, err := net.SplitHostPort(r.Host)
	n, parseErr := strconv.ParseUint(port, 10, 16)
	if err != nil || parseErr != nil || n == 0 || strconv.FormatUint(n, 10) != port ||
		net.JoinHostPort(host, port) != r.Host || !directGatewayPeer(&r, true) {
		return "", ""
	}
	for k := range r.Header {
		if strings.HasPrefix(strings.ToLower(k), "x-forwarded-") || strings.EqualFold(k, "Via") {
			return "", ""
		}
	}
	peer, _, _ := net.SplitHostPort(r.RemoteAddr)
	return scheme + "://" + req.Host, scheme + "://" + r.Host + "/" + net.ParseIP(peer).String()
}

func (g *generatedPreviews) prepare(req *http.Request, b64 string) deliveredImage {
	origin, scope := previewScope(req)
	if len(b64) > 64<<20 {
		return deliveredImage{}
	}
	mime := imageMCPType(b64)
	if mime == "" {
		return deliveredImage{}
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return deliveredImage{}
	}
	result := deliveredImage{thumbnail: thumbnailURI(data, mime)}
	if origin == "" {
		return result
	}
	ext := strings.TrimPrefix(mime, "image/")
	if ext == "jpeg" {
		ext = "jpg"
	}
	ticket := token() + "." + ext
	g.mu.Lock()
	defer g.mu.Unlock()
	for len(g.entries) >= previewMaxCount || g.used+len(data) > previewMaxBytes {
		g.dropFirst()
	}
	g.entries = append(g.entries, generatedPreview{digest(scope + "/" + ticket), mime, data, time.Now().Add(previewTTL)})
	g.used += len(data)
	if g.timer == nil {
		g.timer = time.AfterFunc(previewTTL, g.expire)
	}
	result.url = origin + "/v1/generated/" + ticket
	return result
}

func (g *generatedPreviews) serve(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Cross-Origin-Resource-Policy", "same-origin")
	c.Header("X-Frame-Options", "DENY")
	c.Header("X-Robots-Tag", "noindex, noarchive")
	// A browser navigation from Codex may be cross-site and has no employee
	// Authorization header. The ticket is scoped to this direct connection.
	_, scope := previewScope(c.Request)
	ticket := c.Param("ticket")
	if scope == "" || len(ticket) > 48 {
		c.Status(http.StatusNotFound)
		return
	}
	key := digest(scope + "/" + ticket)
	g.mu.Lock()
	var entry generatedPreview
	for _, item := range g.entries {
		if item.key == key && time.Now().Before(item.until) {
			entry = item
			break
		}
	}
	g.mu.Unlock()
	if entry.data == nil {
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Content-Disposition", "inline")
	c.Data(http.StatusOK, entry.mime, entry.data)
}

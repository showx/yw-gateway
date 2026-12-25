package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
)

func previewRequest(origin, peer string) *http.Request {
	req := httptest.NewRequest("POST", origin+"/v1/responses", nil)
	req.RemoteAddr = peer
	req.Header.Set("Authorization", "Bearer fake-employee-key")
	return req
}

func previewRead(g *generatedPreviews, url, peer string, change func(*http.Request)) *httptest.ResponseRecorder {
	router := gin.New()
	router.GET("/v1/generated/:ticket", g.serve)
	req := httptest.NewRequest("GET", url, nil)
	req.RemoteAddr = peer
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	if change != nil {
		change(req)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func (g *generatedPreviews) put(req *http.Request, b64 string) string {
	return g.prepare(req, b64).url
}

func TestGeneratedPreviewInline(t *testing.T) {
	var g generatedPreviews
	req := previewRequest("http://"+testPrivateIP(1)+":27831", testPrivateIP(2)+":1001")
	img := image.NewRGBA(image.Rect(0, 0, 1024, 1536))
	for y := 0; y < 1536; y++ {
		for x := 0; x < 1024; x++ {
			img.SetRGBA(x, y, color.RGBA{R: byte(x * y), G: byte(x + y), B: byte(x ^ y), A: 255})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	pic := g.prepare(req, base64.StdEncoding.EncodeToString(data.Bytes()))
	payload, ok := strings.CutPrefix(pic.thumbnail, "data:image/jpeg;base64,")
	raw, err := base64.StdEncoding.DecodeString(payload)
	if !ok || err != nil || len(raw) > thumbnailMaxBytes {
		t.Fatal("expected bounded inline JPEG")
	}
	decoded, kind, err := image.Decode(bytes.NewReader(raw))
	if err != nil || kind != "jpeg" || decoded.Bounds().Dy() > 768 || (decoded.Bounds().Dy()*2+1)/3 != decoded.Bounds().Dx() {
		t.Fatal("invalid thumbnail or aspect ratio")
	}
	if !bytes.Equal(previewRead(&g, pic.url, req.RemoteAddr, nil).Body.Bytes(), data.Bytes()) {
		t.Fatal("original image changed")
	}
	msg := pic.markdown()
	if !strings.Contains(msg, "![生成的图片](data:image/jpeg;base64,") || strings.Contains(msg, "![生成的图片](http") || !strings.Contains(msg, pic.url) {
		t.Fatal("missing original or inline preview")
	}
}

func TestGeneratedPreviewBrowser(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g generatedPreviews
		png, _ := base64.StdEncoding.DecodeString(mcpTestPNG)
		for _, tc := range []struct{ origin, peer string }{
			{"http://127.0.0.1:27831", "127.0.0.1"},
			{"http://localhost", "127.0.0.1"},
			{"https://[::1]", "[::1]"},
			{"https://" + testPrivateIP(1) + ":4430", testPrivateIP(2)},
			{"http://[fd00::2]:27831", "[fd00::3]"},
		} {
			req := previewRequest(tc.origin, tc.peer+":2024")
			url := g.put(req, mcpTestPNG)
			ticket, ok := strings.CutPrefix(url, tc.origin+"/v1/generated/")
			b, err := base64.RawURLEncoding.DecodeString(strings.TrimSuffix(ticket, ".png"))
			if !ok || !strings.HasSuffix(ticket, ".png") || err != nil || len(b) != 32 || url == g.put(req, mcpTestPNG) {
				t.Fatal("invalid preview link for", tc.origin)
			}
			for _, port := range []string{":3000", ":3001"} {
				rec := previewRead(&g, url, tc.peer+port, nil)
				h := rec.Header()
				if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), png) || h.Get("Content-Type") != "image/png" ||
					!strings.Contains(h.Get("Cache-Control"), "no-store") || h.Get("Content-Disposition") != "inline" ||
					h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "no-referrer" {
					t.Fatal("invalid browser response", tc.origin, rec.Code)
				}
			}
		}
	})
}

func TestGeneratedPreviewRejectsInvalidInput(t *testing.T) {
	var g generatedPreviews
	req := previewRequest("http://127.0.0.1:27831", "127.0.0.1:1234")
	for _, raw := range []string{"", "not-base64", "data:image/png;base64," + mcpTestPNG, "PHN2Zy8+", mcpTestPNG + "AAAA"} {
		if g.put(req, raw) != "" {
			t.Error("invalid image accepted")
		}
	}
	for _, host := range []string{"", "127.0.0.1:0", "127.0.0.1:65536", "localhost:bad", "localhost:", "localhost:80/path",
		"127.0.0.1:8080@evil.example", "127.0.0.1:443?x", "127.0.0.1:80#bad", "127.0.0.1:80\r\n", "[localhost]:80",
		"::1", "example.org", testPrivateIP(1), "203.0.113.3:80"} {
		req.Host = host
		if g.put(req, mcpTestPNG) != "" {
			t.Error("accepted invalid host", host)
		}
	}
	if g.used != 0 || len(g.entries) != 0 || g.timer != nil {
		t.Fatal("an invalid request was cached")
	}
}

func TestGeneratedPreviewScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g generatedPreviews
		origin, peer := "https://"+testPrivateIP(1)+":27831", testPrivateIP(2)+":1234"
		req := previewRequest(origin, peer)
		url := g.put(req, mcpTestPNG)
		if url == "" {
			t.Fatal("missing preview")
		}
		deny := func(rec *httptest.ResponseRecorder) {
			t.Helper()
			if rec.Code != 404 || rec.Body.Len() != 0 || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
				t.Fatal("preview was accessible outside its original scope")
			}
		}
		deny(previewRead(&g, url, testPrivateIP(3)+":1234", nil))
		deny(previewRead(&g, strings.Replace(url, ".png", ".jpg", 1), peer, nil))
		deny(previewRead(&g, strings.Replace(url, "https://", "http://", 1), peer, nil))
		deny(previewRead(&g, url, peer, func(r *http.Request) { r.Host = testPrivateIP(4) + ":27831" }))
		deny(previewRead(&g, url, peer, func(r *http.Request) { r.Host = testPrivateIP(1) + ":8787" }))
		for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-IP", "X-Forwarded-Proto", "Via"} {
			req := previewRequest(origin, peer)
			req.Header.Set(h, "test")
			if g.put(req, mcpTestPNG) != "" {
				t.Error("accepted proxy", h)
			}
			deny(previewRead(&g, url, peer, func(r *http.Request) { r.Header.Set(h, "test") }))
		}
	})
}

func TestGeneratedPreviewExpiryAndEviction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g generatedPreviews
		req := previewRequest("http://localhost", "127.0.0.1:1234")
		first := g.put(req, mcpTestPNG)
		time.Sleep(time.Minute)
		second := g.put(req, mcpTestPNG)
		time.Sleep(9 * time.Minute)
		synctest.Wait()
		if len(g.entries) != 1 || previewRead(&g, first, req.RemoteAddr, nil).Code != 404 ||
			previewRead(&g, second, req.RemoteAddr, nil).Code != 200 {
			t.Fatal("expected only the first preview to expire")
		}
		for range previewMaxCount {
			g.put(req, mcpTestPNG)
		}
		if len(g.entries) != previewMaxCount || previewRead(&g, second, req.RemoteAddr, nil).Code != 404 {
			t.Fatal("oldest preview not evicted at the entry limit")
		}
		// Reach the byte limit independently of the count limit. Share the
		// backing buffer so the test need not allocate the entire cache.
		for len(g.entries) > previewMaxCount/2 {
			g.dropFirst()
		}
		block := make([]byte, previewMaxBytes/len(g.entries))
		for i := range g.entries {
			g.entries[i].data = block
		}
		g.used = previewMaxBytes
		latest := g.put(req, mcpTestPNG)
		if len(g.entries) != previewMaxCount/2 || g.used > previewMaxBytes || previewRead(&g, latest, req.RemoteAddr, nil).Code != 200 {
			t.Fatal("invalid cache byte count")
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if g.used != 0 || len(g.entries) != 0 || g.timer != nil {
			t.Fatal("expired data retained after timer cleanup")
		}
	})
}

package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestImageReferenceScope(t *testing.T) {
	var r relayRequest
	const body = `{"model":"demo","client_metadata":{"thread_id":"th","turn_id":"turn"},
	  "tools":[{"type":"namespace","name":"mcp__yw_gateway"}],
	  "input":[{"type":"message","role":"user","content":[
	    {"type":"input_image","image_url":"data:image/png;base64,Ag=="},
	    {"type":"input_image","image_url":"data:image/png;base64,AQ=="}]}]}`
	if err := r.parse("/v1/responses", []byte(body)); err != nil {
		t.Fatal(err)
	}
	p := Principal{KeyID: 1, EmployeeID: 3}
	route := Route{ChatProfile: "profile", ChannelID: 8, Name: "demo"}
	var cache imageRefCache
	cache.remember(&p, route, &r)
	ref := imageRefRequest{Thread: "th", Turn: "turn", Count: 1}
	get := func(p Principal, r Route, ref imageRefRequest) string {
		data, ok := cache.attach(&p, r, ref, map[string]json.RawMessage{})
		if !ok {
			return ""
		}
		return string(data)
	}
	if one := get(p, route, ref); !strings.Contains(one, "AQ==") || strings.Contains(one, "Ag==") {
		t.Fatal("wrong image order")
	}
	ref.Count = 2
	if two := get(p, route, ref); !strings.Contains(two, "Ag==") || !strings.Contains(two, "AQ==") {
		t.Fatal("missing reference")
	}
	for _, change := range []func(*Principal, *Route, *imageRefRequest){
		func(p *Principal, _ *Route, _ *imageRefRequest) { p.KeyID++ },
		func(p *Principal, _ *Route, _ *imageRefRequest) { p.EmployeeID++ },
		func(_ *Principal, r *Route, _ *imageRefRequest) { r.ChatProfile = "other" },
		func(_ *Principal, r *Route, _ *imageRefRequest) { r.ChannelID++ },
		func(_ *Principal, r *Route, _ *imageRefRequest) { r.Name = "other" },
		func(_ *Principal, _ *Route, v *imageRefRequest) { v.Thread = "other" },
		func(_ *Principal, _ *Route, v *imageRefRequest) { v.Turn = "other" },
		func(_ *Principal, _ *Route, v *imageRefRequest) { v.Count = 3 },
	} {
		other, dest, scope := p, route, ref
		change(&other, &dest, &scope)
		if get(other, dest, scope) != "" {
			t.Fatal("cross-scope image returned")
		}
	}
	cache.expiry.Stop()
	for k, v := range cache.entries {
		v.until = time.Now().Add(-time.Second)
		cache.entries[k] = v
	}
	if get(p, route, ref) != "" {
		t.Fatal("expired reference returned")
	}
	cache.expire()
	if len(cache.entries) != 0 || cache.used != 0 || cache.expiry != nil {
		t.Fatal("expired image retained")
	}
}

package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestInlineImageStreaming(t *testing.T) {
	const prefix = "data:image/png;base64,"
	block := strings.Repeat("AAAA", 255)
	for i, data := range []string{
		"", "AQ==", "AQI=", "AQID", "A\r\nQ=\n=", "xxx", "A!ID", "AQ==AQ==",
		block + "AQ==\r\n", block + "AQ==AQ==", block + "AQI=\r\nAQID",
		block + "AQ==\n====", strings.Repeat("AQID\n", 4096) + "AQI=",
	} {
		_, err := base64.StdEncoding.DecodeString(data)
		if got, want := inlineImage(prefix+data), data != "" && err == nil; got != want {
			t.Errorf("case %d: inlineImage = %v, want %v", i, got, want)
		}
	}
}

func TestChatGPTHistoryArray(t *testing.T) {
	const image = `{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AQ=="}]}`
	const text = `{"role":"user","content":"describe"}`
	parse := func(raw string) (chatGPTInput, error) {
		var in chatGPTInput
		err := in.parseHistory(map[string]json.RawMessage{"input": json.RawMessage(raw)}, false)
		return in, err
	}
	raw := "[" + image + ", " + text + "]\n"
	in, err := parse(raw)
	if err != nil || len(in.items) != 2 {
		t.Fatalf("replayed %d items: %v", len(in.items), err)
	}
	replayed, err := json.Marshal(in.items)
	if err != nil || !strings.Contains(string(replayed), "data:image/png;base64,AQ==") {
		t.Fatal("inline image missing from history")
	}
	for _, invalid := range []string{
		"[]", "null", text, "[" + image, "[" + image + ",]", "[" + text + "}",
		raw + "null", raw + "[", "[" + image + `,{"role":"user","content":"x","extra":1}]`,
	} {
		if _, err := parse(invalid); err == nil {
			t.Errorf("accepted malformed history %q", invalid)
		}
	}
}

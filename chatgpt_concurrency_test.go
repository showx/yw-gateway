package main

import "testing"

func TestChatGPTAccountKey(t *testing.T) {
	if chatGPTAccountKey(" Person@Example.org ", "one") != chatGPTAccountKey("person@example.org", "two") {
		t.Fatal("duplicate logins should share one limit")
	}
	if chatGPTAccountKey(" ", "one") == chatGPTAccountKey("", "two") ||
		chatGPTAccountKey("", "one") == chatGPTAccountKey("one", "two") {
		t.Fatal("missing emails must use an independent profile key")
	}
}

func TestChatGPTSlotsConcurrent(t *testing.T) {
	var app App
	limit := app.currentTrafficPolicy().ChatGPTConcurrency
	if limit != 2 {
		t.Fatalf("unexpected default limit %d", limit)
	}
	const attempts = 64
	start := make(chan struct{})
	results := make(chan func(), attempts)
	for range attempts {
		go func() {
			<-start
			results <- app.chatGPTSlots.acquire("shared", limit)
		}()
	}
	close(start)
	var releases []func()
	for range attempts {
		if release := <-results; release != nil {
			releases = append(releases, release)
		}
	}
	if len(releases) != limit {
		t.Fatalf("admitted %d of %d, want %d", len(releases), attempts, limit)
	}
	for _, release := range releases {
		if app.chatGPTSlots.acquire("shared", 1) != nil {
			t.Fatal("lowering the limit must retain existing requests")
		}
		release()
	}
	first := app.chatGPTSlots.acquire("shared", 1)
	second := app.chatGPTSlots.acquire("shared", 2)
	if first == nil || second == nil {
		t.Fatal("release or increased limit did not take effect")
	}
	first()
	second()
	if len(app.chatGPTSlots.active) != 0 {
		t.Fatal("idle accounts retained")
	}
}

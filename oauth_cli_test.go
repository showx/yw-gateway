package main

import (
	"context"
	"net"
	"net/url"
	"os"
	"testing"
	"time"
)

func TestOfficialAuthorizationStartAndCancel(t *testing.T) {
	if os.Getenv("YW_CHECK_OAUTH") != "1" {
		t.Skip("opt in: start and immediately cancel a new isolated sign-in")
	}
	probe, e := net.Listen("tcp4", "127.0.0.1:1455")
	if e != nil {
		t.Fatal("callback port in use")
	}
	probe.Close()
	profile, err := createProfile()
	if err != nil {
		t.Fatal(err)
	}
	defer discardProfile(profile)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	p, err := openCodex(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var current struct{ Account any }
	if p.Call("account/read", map[string]bool{"refreshToken": false}, &current) != nil || current.Account != nil {
		t.Fatal("expected new empty profile")
	}
	var v struct{ AuthURL, LoginID, Type string }
	if err = p.Call("account/login/start", map[string]string{"type": "chatgpt"}, &v); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(v.AuthURL)
	if err != nil || callbackState(v.AuthURL) == "" || v.LoginID == "" || v.Type != "chatgpt" {
		t.Fatal("expected browser OAuth with a validated local callback")
	}
	t.Log("official authorization host", u.Hostname())
	if err = p.Call("account/login/cancel", map[string]string{"loginId": v.LoginID}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestOfficialEmptyThread(t *testing.T) {
	if os.Getenv("YW_CHECK_OAUTH") != "1" {
		t.Skip("opt in: create an isolated thread without sending any prompt")
	}
	profile, err := createProfile()
	if err != nil {
		t.Fatal(err)
	}
	defer discardProfile(profile)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	p, err := openCodex(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := startTextThread(p, "gpt-5.4"); err != nil {
		t.Fatal(err)
	}
	if err := p.Call("account/read", map[string]bool{"refreshToken": false}, nil); err != nil {
		t.Fatal(err)
	}
	for _, ev := range p.queue {
		t.Log(ev.Method)
	}
}

// Optional protocol check. Use a fresh CLI home, never visit the verification
// page, never print the device code and cancel before any account signs in.
func TestOfficialDeviceStartAndCancel(t *testing.T) {
	if os.Getenv("YW_CHECK_DEVICE") != "1" {
		t.Skip("opt in: obtain and discard a fresh device challenge")
	}
	t.Chdir(t.TempDir())
	profile, err := createProfile()
	if err != nil {
		t.Fatal(err)
	}
	defer discardProfile(profile)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	p, err := openCodex(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var b loginStart
	if err = p.Call("account/login/start", map[string]string{"type": "chatgptDeviceCode"}, &b); err != nil {
		t.Fatal("unable to start isolated device sign-in")
	}
	j := pendingLogin{state: loginState{Method: "device"}}
	if !j.prepare(b) {
		t.Fatal("unrecognized device sign-in contract")
	}
	if err = p.Call("account/login/cancel", map[string]string{"loginId": b.LoginID}, nil); err != nil {
		t.Fatal("unable to cancel device sign-in")
	}
}

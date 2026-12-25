package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestUnifiedLogin(t *testing.T) {
	_, do := teamTestClient(t, integrationApp(t))
	const login = "/admin/api/login"
	rootPassword := token()
	do("POST", "/admin/api/setup", integrationJSON{"password": rootPassword}, nil, 200)

	for _, name := range []string{"", "  ", "unknown.user"} {
		do("POST", login, integrationJSON{"username": name, "password": rootPassword}, nil, 401)
	}
	do("POST", "/team/api/login", integrationJSON{"username": "admin", "password": rootPassword}, nil, 401)

	signIn := func(name, password, portal, role string, mustChange bool) *http.Cookie {
		t.Helper()
		body := integrationJSON{"username": " " + strings.ToUpper(name) + " ", "password": password}
		rec := do("POST", login, body, nil, 200)
		s := readIntegration[integrationJSON](t, rec.Body.Bytes())
		if s["authenticated"] != true || s["portal"] != portal {
			t.Fatalf("wrong destination for %s", name)
		}
		wantName, wantPath := cookie, "/admin/api"
		if portal == "team" {
			wantName, wantPath = teamCookieName, "/team/api"
			if s["username"] != name || s["role"] != role || s["must_change"] != mustChange {
				t.Fatalf("wrong team identity or password state for %s", name)
			}
		}
		cs := rec.Result().Cookies()
		if len(cs) != 1 || cs[0].Name != wantName || cs[0].Path != wantPath || !cs[0].HttpOnly || cs[0].SameSite != http.SameSiteStrictMode {
			t.Fatalf("wrong login cookie for %s", name)
		}
		return cs[0]
	}

	root := signIn("admin", rootPassword, "console", "", false)
	do("GET", "/team/api/traffic", nil, root, 401)
	do("POST", "/admin/api/teams", integrationJSON{"name": "A", "member_ids": []int{}}, root, 200)
	for _, role := range []string{"leader", "admin"} {
		name := "reports." + role
		body := integrationJSON{"name": name, "username": name, "role": role, "enabled": true}
		if role == "leader" {
			body["team_ids"], body["can_view_logs"], body["can_view_cost"] = []int{1}, false, false
		}
		rec := do("POST", "/admin/api/leaders", body, root, 200)
		temp := readIntegration[struct{ Password string }](t, rec.Body.Bytes()).Password
		do("POST", login, integrationJSON{"username": name, "password": rootPassword}, nil, 401)
		first := signIn(name, temp, "team", role, true)
		do("GET", "/team/api/traffic", nil, first, 401)
		password := token()
		do("POST", "/team/api/password", integrationJSON{"old_password": temp, "password": password}, first, 200)
		current := signIn(name, password, "team", role, false)
		do("GET", "/team/api/traffic", nil, current, 200)
		do("GET", "/admin/api/settings", nil, current, 401)
	}
}

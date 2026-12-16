package server

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"hustorbit-backend/internal/store"
)

func loginAdminFixture(t *testing.T, h http.Handler, nickname string) string {
	t.Helper()
	body, err := json.Marshal(credentials{Nickname: nickname, Password: "plan password"})
	if err != nil {
		t.Fatal(err)
	}
	return bodyAs[testAuthResult](t, call(t, h, "POST", "/api/v1/auth/login", string(body), "", 200)).Token
}

func TestAdminAccountsAndOverview(t *testing.T) {
	db, h := openContractServer(t, filepath.Join(t.TempDir(), "admin.db"))
	const base = "/api/v1/admin/"
	const users = base + "users"
	provision := func(nick, role string) string {
		old := plannerToken(t, h, nick)
		if err := db.SetRole(t.Context(), nick, role); err != nil {
			t.Fatal(err)
		}
		call(t, h, "GET", "/api/v1/me", "", old, 401)
		return loginAdminFixture(t, h, nick)
	}
	admin := provision("站点管理员", "admin")
	operator := provision("内容运营", "operator")
	student := plannerToken(t, h, "Tester甲")
	publishPlanEdition(t, db, planningEdition())
	call(t, h, "POST", favoritePath, "", student, 204)
	call(t, h, "GET", users, "", "", 401)
	call(t, h, "GET", base+"overview", "", student, 403)
	call(t, h, "GET", users, "", student, 403)
	call(t, h, "GET", users, "", operator, 403)
	overview := bodyAs[store.AdminOverview](t, call(t, h, "GET", base+"overview", "", operator, 200))
	if overview.Users != 3 || overview.Competitions != 1 || overview.Favorites != 1 || len(overview.Popular) != 1 || len(overview.Trend) != 30 {
		t.Fatalf("overview: %+v", overview)
	}
	type result struct {
		Items []store.AdminUser
		Total int
	}
	call(t, h, "GET", users+"?pageSize=101", "", admin, 400)
	call(t, h, "GET", users+"?role=all", "", admin, 400)
	page := bodyAs[result](t, call(t, h, "GET", users+"?page=2&pageSize=2", "", admin, 200))
	if page.Total != 3 || len(page.Items) != 1 || page.Items[0].Role != "admin" {
		t.Fatalf("page: %+v", page)
	}
	call(t, h, "PATCH", users+"/"+page.Items[0].ID, `{"version":1,"disabled":true}`, admin, 403)
	res := call(t, h, "GET", users+"?q=TEST&status=active&role=student", "", admin, 200)
	listing := bodyAs[result](t, res)
	if listing.Total != 1 || listing.Items[0].LastLoginAt == nil || strings.Contains(strings.ToLower(res.Body.String()), "password") || res.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(res.Body.String())
	}
	path := users + "/" + listing.Items[0].ID
	call(t, h, "PATCH", path, `{"role":"admin","version":0}`, operator, 403)
	call(t, h, "PATCH", path, `{"role":"owner","version":0}`, admin, 400)
	call(t, h, "PATCH", path, `{"role":"admin","disabled":false,"version":0}`, admin, 400)
	call(t, h, "PATCH", path, `{"disabled":true}`, admin, 400)
	call(t, h, "PATCH", path, `{"disabled":true,"version":0}`, admin, 204)
	call(t, h, "GET", "/api/v1/me", "", student, 401)
	disabled := bodyAs[result](t, call(t, h, "GET", users+"?status=disabled", "", admin, 200))
	if disabled.Total != 1 || !disabled.Items[0].Disabled || disabled.Items[0].Version != 1 {
		t.Fatalf("disabled filter: %+v", disabled)
	}
	assertErrorCode(t, call(t, h, "POST", "/api/v1/auth/login", `{"nickname":"Tester甲","password":"plan password"}`, "", 403), "ACCOUNT_DISABLED")
	call(t, h, "PATCH", path, `{"disabled":false,"version":0}`, admin, 409)
	call(t, h, "PATCH", path, `{"disabled":false,"version":1}`, admin, 204)
	call(t, h, "GET", "/api/v1/me", "", student, 401)
	student = loginAdminFixture(t, h, "Tester甲")
	call(t, h, "PATCH", path, `{"role":"operator","version":2}`, admin, 204)
	call(t, h, "GET", "/api/v1/me", "", student, 401)
	call(t, h, "GET", base+"competitions", "", loginAdminFixture(t, h, "Tester甲"), 200)
	audit := call(t, h, "GET", base+"audit?kind=users", "", admin, 200).Body.String()
	if !strings.Contains(audit, "role_operator") || strings.Contains(audit, "previous") {
		t.Fatal(audit)
	}
	for _, query := range []string{"", "?kind=users"} {
		if got := call(t, h, "GET", base+"audit"+query, "", operator, 200).Body.String(); strings.Contains(got, `"users"`) {
			t.Fatal(got)
		}
	}
}

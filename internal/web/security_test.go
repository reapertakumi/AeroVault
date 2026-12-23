package web

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/reapertakumi/aerovault/internal/auth"
)

func davAs(t *testing.T, h *harness, user, pass string) int {
	t.Helper()
	req, _ := http.NewRequest("PROPFIND", h.srv.URL+"/dav/", nil)
	req.SetBasicAuth(user, pass)
	req.Header.Set("Depth", "0")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	return r.StatusCode
}

func login(t *testing.T, h *harness, body string) (*http.Client, map[string]any, int) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/login", strings.NewReader(body))
	req.Header.Set("X-AV", "1")
	r, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	json.NewDecoder(r.Body).Decode(&out)
	r.Body.Close()
	return c, out, r.StatusCode
}

func post(t *testing.T, h *harness, c *http.Client, path, body string) (map[string]any, int) {
	t.Helper()
	req, _ := http.NewRequest("POST", h.srv.URL+path, strings.NewReader(body))
	req.Header.Set("X-AV", "1")
	r, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	json.NewDecoder(r.Body).Decode(&out)
	r.Body.Close()
	return out, r.StatusCode
}

func TestTwoStepLoginAndAppPasswords(t *testing.T) {
	h := newHarness(t)
	const creds = `{"username":"alice","password":"alice-password"}`

	// set up: the secret is only saved once a right code comes back
	var setup struct{ Secret, URI, QR string }
	decode(t, h.do("POST", "/api/me/2fa/setup", "", nil), &setup)
	if len(setup.Secret) != 32 || !strings.HasPrefix(setup.URI, "otpauth://totp/AeroVault:alice?") || !strings.HasPrefix(setup.QR, "<svg") {
		t.Fatalf("setup: %+v", setup)
	}
	if _, code := post(t, h, h.client, "/api/me/2fa/enable", `{"secret":"`+setup.Secret+`","code":"000000","password":"alice-password"}`); code != 400 {
		t.Fatalf("wrong code accepted: %d", code)
	}
	good := auth.TOTP(setup.Secret, time.Now())
	if _, code := post(t, h, h.client, "/api/me/2fa/enable", `{"secret":"`+setup.Secret+`","code":"`+good+`","password":"nope-nope"}`); code != 403 {
		t.Fatalf("wrong password accepted: %d", code)
	}
	// someone else signed in before 2FA is turned on loses that session
	other, _, _ := login(t, h, creds)
	out, code := post(t, h, h.client, "/api/me/2fa/enable", `{"secret":"`+setup.Secret+`","code":"`+good+`","password":"alice-password"}`)
	if code != 200 {
		t.Fatalf("enable: %d %v", code, out)
	}
	codes := out["recoveryCodes"].([]any)
	if len(codes) != 10 {
		t.Fatalf("recovery codes: %v", codes)
	}
	if r := h.do("GET", "/api/me", "", nil); r.StatusCode != 200 {
		t.Fatalf("this browser stays signed in: %d", r.StatusCode)
	}
	if r, _ := other.Get(h.srv.URL + "/api/me"); r.StatusCode != 401 {
		t.Fatalf("other session survived: %d", r.StatusCode)
	}

	// the password alone no longer signs in
	c, out, code := login(t, h, creds)
	if code != 200 || out["twoFactor"] != true || out["user"] != nil {
		t.Fatalf("password step: %d %v", code, out)
	}
	ticket := out["ticket"].(string)
	if r, _ := c.Get(h.srv.URL + "/api/me"); r.StatusCode != 401 {
		t.Fatalf("signed in without the code: %d", r.StatusCode)
	}
	// the code just used to turn it on cannot be used again
	if _, code := post(t, h, c, "/api/login/2fa", `{"ticket":"`+ticket+`","code":"`+good+`"}`); code != 401 {
		t.Fatalf("replayed code: %d", code)
	}
	if _, code := post(t, h, c, "/api/login/2fa", `{"ticket":"`+ticket+`","code":"`+codes[0].(string)+`"}`); code != 200 {
		t.Fatalf("recovery code: %d", code)
	}
	if r, _ := c.Get(h.srv.URL + "/api/me"); r.StatusCode != 200 {
		t.Fatalf("not signed in after the code: %d", r.StatusCode)
	}
	// a recovery code works once
	c, out, _ = login(t, h, creds)
	if _, code := post(t, h, c, "/api/login/2fa", `{"ticket":"`+out["ticket"].(string)+`","code":"`+strings.ToUpper(codes[0].(string))+`"}`); code != 401 {
		t.Fatalf("used recovery code accepted: %d", code)
	}
	// a ticket allows only a few tries
	for i := 0; i < 5; i++ {
		post(t, h, c, "/api/login/2fa", `{"ticket":"`+out["ticket"].(string)+`","code":"111111"}`)
	}
	h.s.Limiter.Success("127.0.0.1")
	if _, code := post(t, h, c, "/api/login/2fa", `{"ticket":"`+out["ticket"].(string)+`","code":"`+codes[1].(string)+`"}`); code != 410 {
		t.Fatalf("ticket after 6 tries: %d", code)
	}

	// WebDAV: the account password stops working, app passwords work
	h.s.Limiter.Success("127.0.0.1")
	if s := davAs(t, h, "alice", "alice-password"); s != 401 {
		t.Fatalf("WebDAV with password and 2FA on: %d", s)
	}
	out, code = post(t, h, h.client, "/api/me/app-passwords", `{"name":"Laptop"}`)
	if code != 201 {
		t.Fatalf("create app password: %d %v", code, out)
	}
	pw := out["password"].(string)
	id := int64(out["item"].(map[string]any)["id"].(float64))
	if len(pw) != 19 {
		t.Fatalf("app password %q", pw)
	}
	h.s.Limiter.Success("127.0.0.1")
	if s := davAs(t, h, "alice", pw); s != 207 {
		t.Fatalf("WebDAV with app password: %d", s)
	}
	if s := davAs(t, h, "alice", strings.ToUpper(strings.ReplaceAll(pw, "-", ""))); s != 207 {
		t.Fatalf("app password typed without dashes: %d", s)
	}
	if _, _, code := login(t, h, `{"username":"alice","password":"`+pw+`"}`); code != 401 {
		t.Fatalf("app password opened the web UI: %d", code)
	}
	var sec struct {
		TwoFactor    bool
		RecoveryLeft int
		AppPasswords []auth.AppPassword
	}
	decode(t, h.do("GET", "/api/me/security", "", nil), &sec)
	if !sec.TwoFactor || sec.RecoveryLeft != 9 || len(sec.AppPasswords) != 1 || sec.AppPasswords[0].LastUsed == 0 {
		t.Fatalf("security: %+v", sec)
	}
	if r := h.do("DELETE", "/api/me/app-passwords/"+itoa(id), "", nil); r.StatusCode != 200 {
		t.Fatalf("delete app password: %d", r.StatusCode)
	}
	h.s.Limiter.Success("127.0.0.1")
	if s := davAs(t, h, "alice", pw); s != 401 {
		t.Fatalf("deleted app password still works: %d", s)
	}

	// an admin can turn it off for someone who lost their phone
	if _, code := post(t, h, h.client, "/api/admin/users/1/2fa-off", ``); code != 200 {
		t.Fatalf("admin reset: %d", code)
	}
	if _, out, code := login(t, h, creds); code != 200 || out["user"] == nil {
		t.Fatalf("password login after reset: %d %v", code, out)
	}
	h.s.Limiter.Success("127.0.0.1")
	if s := davAs(t, h, "alice", "alice-password"); s != 207 {
		t.Fatalf("WebDAV with password after reset: %d", s)
	}
}

func TestHomeStarsAndSafeSave(t *testing.T) {
	h := newHarness(t)
	put := func(p, body, q string) *http.Response {
		return h.do("PUT", "/api/files/content?path="+p+q, body, nil)
	}
	h.do("POST", "/api/files/mkdir", `{"path":"/Notes"}`, nil)
	put("/Notes/todo.md", "# Todo", "")
	put("/cat.jpg", string(jpegBytes(40, 30)), "&mtime=1000000000000") // an old photo uploaded now
	put("/old.txt", "x", "&mtime=1000000000000")

	for _, p := range []string{"/Notes", "/Notes/todo.md"} {
		if r := h.do("POST", "/api/star", `{"path":"`+p+`","starred":true}`, nil); r.StatusCode != 200 {
			t.Fatalf("star %s: %d", p, r.StatusCode)
		}
	}
	if r := h.do("POST", "/api/star", `{"path":"/missing","starred":true}`, nil); r.StatusCode != 404 {
		t.Fatalf("star missing: %d", r.StatusCode)
	}
	var home struct {
		Starred, Recent, Media []homeItem
	}
	decode(t, h.do("GET", "/api/home", "", nil), &home)
	if len(home.Starred) != 2 || home.Starred[0].Path != "/Notes" || !home.Starred[0].IsDir || home.Starred[1].Path != "/Notes/todo.md" {
		t.Fatalf("starred: %+v", home.Starred)
	}
	if len(home.Media) != 1 || home.Media[0].Path != "/cat.jpg" || home.Media[0].Added < time.Now().Unix()-60 {
		t.Fatalf("media (uploaded now, though taken in 2001): %+v", home.Media)
	}
	if len(home.Recent) != 2 || !home.Recent[0].Starred && !home.Recent[1].Starred {
		t.Fatalf("recent: %+v", home.Recent)
	}

	// listing shows the star; renaming the folder keeps it; unstar drops it
	var list struct {
		Entries []struct {
			Name    string
			Starred bool
		}
	}
	decode(t, h.do("GET", "/api/files?path=/Notes", "", nil), &list)
	if len(list.Entries) != 1 || !list.Entries[0].Starred {
		t.Fatalf("listing: %+v", list)
	}
	h.do("POST", "/api/files/move", `{"from":"/Notes","to":"/Journal"}`, nil)
	decode(t, h.do("GET", "/api/home", "", nil), &home)
	if len(home.Starred) != 2 || home.Starred[0].Path != "/Journal" || home.Starred[1].Path != "/Journal/todo.md" {
		t.Fatalf("starred after rename: %+v", home.Starred)
	}
	h.do("POST", "/api/star", `{"path":"/Journal","starred":false}`, nil)
	decode(t, h.do("GET", "/api/home", "", nil), &home)
	if len(home.Starred) != 1 {
		t.Fatalf("after unstar: %+v", home.Starred)
	}

	// safe save: the editor sends the mtime it opened
	var st struct {
		Mtime   int64
		Version string
	}
	decode(t, put("/Journal/todo.md", "# Todo\n- one", "&overwrite=1"), &st)
	if st.Mtime == 0 || st.Version == "" {
		t.Fatalf("no version after save: %+v", st)
	}
	if r := h.do("GET", "/api/files/content?path=/Journal/todo.md", "", nil); r.Header.Get("X-AV-Version") != st.Version {
		t.Fatalf("download version %q, want %q", r.Header.Get("X-AV-Version"), st.Version)
	}
	// changed elsewhere within the same second
	put("/Journal/todo.md", "# Todo\n- two", "&overwrite=1")
	if r := put("/Journal/todo.md", "stale", "&overwrite=1&ifVersion="+st.Version); r.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("stale save: %d", r.StatusCode)
	}
	r := h.do("GET", "/api/files/content?path=/Journal/todo.md", "", nil)
	r.Body.Close()
	if r := put("/Journal/todo.md", "fresh", "&overwrite=1&ifVersion="+r.Header.Get("X-AV-Version")); r.StatusCode != 201 {
		t.Fatalf("save: %d", r.StatusCode)
	}
}

func TestUpdateEndpoint(t *testing.T) {
	h := newHarness(t)
	var i map[string]any
	decode(t, h.do("GET", "/api/admin/update", "", nil), &i)
	if i["enabled"] != false {
		t.Fatalf("%v", i)
	}
}

// A device with an old password must not keep the others at the same address
// from connecting with their app passwords.
func TestAppPasswordGetsThroughLockout(t *testing.T) {
	h := newHarness(t)
	out, code := post(t, h, h.client, "/api/me/app-passwords", `{"name":"Windows drive"}`)
	if code != 201 {
		t.Fatalf("create app password: %d %v", code, out)
	}
	for range 5 {
		if s := davAs(t, h, "alice", "old-password"); s != 401 {
			t.Fatalf("wrong password: %d", s)
		}
	}
	if s := davAs(t, h, "alice", out["password"].(string)); s != 207 {
		t.Fatalf("app password during a lockout: %d", s)
	}
	// the lockout still holds for everything that could be guessed
	if s := davAs(t, h, "alice", "alice-password"); s != 429 {
		t.Fatalf("account password during a lockout: %d", s)
	}
}

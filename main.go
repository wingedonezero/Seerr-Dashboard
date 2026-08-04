// Seerr Dashboard — server.
//
// Serves the dashboard page, stores the Seerr connection + custom marks in
// /config (so they survive container updates and are shared by every browser),
// and relays /api/v1/* calls to Seerr with the stored API key — Seerr sends no
// CORS headers, and relaying also keeps the key out of the browser entirely.
package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed static/index.html
var indexHTML []byte

var (
	configDir = envOr("CONFIG_DIR", "/config")
	port      = envOr("PORT", "8423")

	mu     sync.Mutex
	client = &http.Client{Timeout: 25 * time.Second}
)

var markKinds = []string{"downloading", "buy"}

type settings struct {
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// ---------------- storage ----------------

func settingsPath() string { return filepath.Join(configDir, "settings.json") }
func marksPath() string    { return filepath.Join(configDir, "marks.json") }

func loadJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// saveJSON writes atomically: temp file in the same dir, fsync, rename.
func saveJSON(path string, v any) error {
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(configDir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func getSettings() settings {
	var s settings
	_ = loadJSON(settingsPath(), &s)
	return s
}

func getMarks() map[string][]string {
	raw := map[string][]string{}
	_ = loadJSON(marksPath(), &raw)
	m := map[string][]string{}
	for _, kind := range markKinds {
		m[kind] = dedupeSorted(raw[kind])
	}
	return m
}

func dedupeSorted(keys []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, k := range keys {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// ---------------- seerr ----------------

func normBase(u string) string {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	if u != "" && !strings.HasPrefix(strings.ToLower(u), "http://") && !strings.HasPrefix(strings.ToLower(u), "https://") {
		u = "http://" + u
	}
	return u
}

func seerrGet(base, key, path string) (*http.Response, error) {
	req, err := http.NewRequest("GET", base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Api-Key", key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "seerr-dashboard")
	return client.Do(req)
}

// testConnection returns (ok, human-readable message).
func testConnection(base, key string) (bool, string) {
	resp, err := seerrGet(base, key, "/api/v1/request?take=1&skip=0")
	if err != nil {
		return false, fmt.Sprintf("Could not reach %s — %s", base, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return false, fmt.Sprintf("Seerr rejected the API key (HTTP %d). Copy it from Seerr → Settings → General → API Key.", resp.StatusCode)
	case resp.StatusCode == 404:
		return false, "Reached a server, but it does not answer like Seerr (404 on /api/v1/request). Check the URL — include the port."
	case resp.StatusCode != 200:
		return false, fmt.Sprintf("Seerr answered with HTTP %d.", resp.StatusCode)
	}
	var data struct {
		Results  *json.RawMessage `json:"results"`
		PageInfo *struct {
			Results *int `json:"results"`
		} `json:"pageInfo"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data); err != nil || data.Results == nil {
		return false, "That URL answered, but not like Seerr — probably not a Seerr instance."
	}
	if data.PageInfo != nil && data.PageInfo.Results != nil {
		return true, fmt.Sprintf("Connected — %d requests found.", *data.PageInfo.Results)
	}
	return true, "Connected."
}

// ---------------- helpers ----------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func proxyError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"proxyError": msg})
}

// ---------------- routes ----------------

func handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}
	// image updates ship page changes; don't let a stale copy linger
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(indexHTML)
}

func handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		s := getSettings()
		var base any
		if s.BaseURL != "" {
			base = s.BaseURL
		}
		writeJSON(w, 200, map[string]any{
			"configured": s.BaseURL != "" && s.APIKey != "",
			"baseUrl":    base,
		})
	case "POST":
		var body settings
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]any{"ok": false, "message": "Body must be JSON."})
			return
		}
		base := normBase(body.BaseURL)
		key := strings.TrimSpace(body.APIKey)
		mu.Lock()
		defer mu.Unlock()
		if key == "" { // blank key on the settings screen means "keep the saved one"
			key = strings.TrimSpace(getSettings().APIKey)
		}
		if base == "" || key == "" {
			writeJSON(w, 400, map[string]any{"ok": false, "message": "Both the Seerr URL and API key are needed."})
			return
		}
		ok, msg := testConnection(base, key)
		if !ok {
			writeJSON(w, 400, map[string]any{"ok": false, "message": msg})
			return
		}
		if err := saveJSON(settingsPath(), settings{BaseURL: base, APIKey: key}); err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "message": "Could not save settings: " + err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "message": msg, "baseUrl": base})
	default:
		writeJSON(w, 405, map[string]any{"ok": false, "message": "Method not allowed."})
	}
}

func handleMarks(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/marks" && r.Method == "GET" {
		writeJSON(w, 200, getMarks())
		return
	}
	kind := strings.TrimPrefix(r.URL.Path, "/api/marks/")
	valid := false
	for _, k := range markKinds {
		if kind == k {
			valid = true
		}
	}
	if !valid || strings.Contains(kind, "/") {
		writeJSON(w, 404, map[string]any{"ok": false, "message": fmt.Sprintf("Unknown mark kind %q", kind)})
		return
	}
	if r.Method != "PUT" {
		writeJSON(w, 405, map[string]any{"ok": false, "message": "Method not allowed."})
		return
	}
	var body struct {
		Keys *[]string `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil || body.Keys == nil {
		writeJSON(w, 400, map[string]any{"ok": false, "message": `Body must be {"keys": ["movie:123", ...]}`})
		return
	}
	mu.Lock()
	defer mu.Unlock()
	marks := getMarks()
	marks[kind] = dedupeSorted(*body.Keys)
	if err := saveJSON(marksPath(), marks); err != nil {
		writeJSON(w, 500, map[string]any{"ok": false, "message": "Could not save marks: " + err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func handleRelay(w http.ResponseWriter, r *http.Request) {
	s := getSettings()
	base := normBase(s.BaseURL)
	if base == "" || s.APIKey == "" {
		proxyError(w, 409, "No Seerr connection configured yet.")
		return
	}
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/upstream")
	if !strings.HasPrefix(path, "/api/v1/") {
		proxyError(w, 403, "Only /api/v1/ paths are relayed.")
		return
	}
	if r.Method != "GET" {
		proxyError(w, 405, "Only GET is relayed.")
		return
	}
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	resp, err := seerrGet(base, s.APIKey, path)
	if err != nil {
		proxyError(w, 502, fmt.Sprintf("%s%s -> %s", base, path, err))
		return
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(resp.StatusCode) // pass Seerr's own errors (401/404…) through
	_, _ = io.Copy(w, resp.Body)
}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("/", handleIndex)
	mux.HandleFunc("/api/settings", handleSettings)
	mux.HandleFunc("/api/marks", handleMarks)
	mux.HandleFunc("/api/marks/", handleMarks)
	mux.HandleFunc("/upstream/", handleRelay)

	addr := ":" + port
	log.Printf("Seerr Dashboard listening on %s (config in %s)", addr, configDir)
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

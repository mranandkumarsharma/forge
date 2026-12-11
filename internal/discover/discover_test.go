package discover

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSuggest(t *testing.T) {
	root := filepath.Join(t.TempDir(), "shop")
	os.MkdirAll(root, 0o700)
	write(t, root, "docker-compose.yml", `
services:
  db:
    image: postgres
    ports: ["127.0.0.1:5432:5432"]
  cache:
    image: redis
    ports:
      - "6379"          # not published
      - target: 6379
        published: 6380
  web:
    ports: ["8000-8010:8000-8010"]  # range: skipped
`)
	write(t, root, "package.json", `{"scripts": {"dev": "vite", "storybook": "storybook dev -p 6007", "build": "vite build"}}`)
	write(t, root, ".env", "DATABASE_URL=postgres://user:secret@x/db\nexport PORT=\"4000\"\n")
	write(t, root, "Procfile", "web: bundle exec rails s -p 3001\nworker: sidekiq\n")

	got := map[int]Suggestion{}
	for _, s := range Suggest(root) {
		got[s.Port] = s
		if s.Project != root {
			t.Errorf("project = %q", s.Project)
		}
	}
	want := map[int]string{5432: "db", 6380: "cache", 5173: "shop", 6007: "shop-storybook", 4000: "shop", 3001: "shop-web"}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for port, name := range want {
		if got[port].Name != name {
			t.Errorf("port %d: %+v, want name %s", port, got[port], name)
		}
	}
	if got[5432].Owner != "docker" || got[5173].Owner != "" {
		t.Error("owner should be docker only for Compose services")
	}
	for _, s := range got {
		if s.Source == "" {
			t.Errorf("no source: %+v", s)
		}
	}
}

func TestNothingToSuggest(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "package.json", `{"scripts": {"build": "tsc"}}`)
	write(t, dir, "docker-compose.yml", "not: [valid")
	if s := Suggest(dir); len(s) != 0 {
		t.Fatalf("got %+v", s)
	}
}

func TestPortFlagForms(t *testing.T) {
	for cmd, want := range map[string]string{
		"next dev --port 3100": "3100", "next dev --port=3200": "3200", "PORT=3300 node server.js": "3300", "serve -p 8081": "8081",
	} {
		if m := portFlag.FindStringSubmatch(cmd); m == nil || m[1] != want {
			t.Errorf("%q: %v", cmd, m)
		}
	}
}

func TestRunnables(t *testing.T) {
	root := filepath.Join(t.TempDir(), "shop")
	os.MkdirAll(root, 0o700)
	write(t, root, "package.json", `{"scripts": {"dev": "vite", "start": "node server.js"}}`)
	write(t, root, "pnpm-lock.yaml", "")
	write(t, root, "compose.yaml", "services: {db: {image: postgres}}")
	write(t, root, "Procfile", "web: rails s\n# comment: no\nworker: sidekiq\n")
	got := map[string]string{}
	for _, r := range Runnables(root) {
		got[r.Name] = r.Display
		if r.ID == "" || r.Project != root {
			t.Errorf("runnable = %+v", r)
		}
	}
	want := map[string]string{"dev": "pnpm run dev", "compose": "docker compose -f compose.yaml up -d", "web": "/bin/sh -c rails s", "worker": "/bin/sh -c sidekiq"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
}

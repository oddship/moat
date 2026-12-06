package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildOpenGraph(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	files := map[string]string{
		"config.toml": `site_name = "Move Alarm"
base_path = "/project"
[open_graph]
site_url = "https://example.com/project/"
image = "_static/card image.jpg"
image_alt = "Person doing a jumping jack"
`,
		"index.md": `---
title: "Move & Alarm"
description: 'A "simple" alarm'
layout: landing
---
# Home
`,
		"setup.md": `---
title: Setup
url: start
open_graph:
  image: https://images.example.net/start.jpg?x=1&y=2
  image_alt: A phone on a stand
---
# Setup
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(src, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := LoadConfig(filepath.Join(src, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := Build(src, dst, cfg); err != nil {
		t.Fatal(err)
	}
	tests := map[string][]string{
		"index.html": {
			`property="og:type" content="website"`,
			`property="og:title" content="Move &amp; Alarm"`,
			`property="og:description" content="A &#34;simple&#34; alarm"`,
			`property="og:url" content="https://example.com/project/"`,
			`property="og:image" content="https://example.com/project/_static/card%20image.jpg"`,
			`property="og:image:alt" content="Person doing a jumping jack"`,
		},
		"start/index.html": {
			`property="og:url" content="https://example.com/project/start/"`,
			`property="og:image" content="https://images.example.net/start.jpg?x=1&amp;y=2"`,
			`property="og:image:alt" content="A phone on a stand"`,
		},
	}
	for file, wants := range tests {
		output, err := os.ReadFile(filepath.Join(dst, file))
		if err != nil {
			t.Fatal(err)
		}
		head, _, _ := strings.Cut(string(output), "</head>")
		for _, want := range wants {
			if !strings.Contains(head, want) {
				t.Errorf("%s is missing head metadata %s", file, want)
			}
		}
	}
}

func TestOpenGraphRequiresOptInAndValidURLs(t *testing.T) {
	withoutOptIn, err := buildOpenGraph(nil, OpenGraphConfig{}, OpenGraphImage{Image: "cover.png"}, "/")
	if err != nil || withoutOptIn != nil {
		t.Fatal("frontmatter alone enabled Open Graph")
	}
	if _, err := (OpenGraphConfig{Image: "cover.png"}).baseURL(); err == nil {
		t.Fatal("default image was accepted without a site URL")
	}
	for _, raw := range []string{"/project", "javascript:alert(1)", "https://example.com/?q=1"} {
		if _, err := (OpenGraphConfig{SiteURL: raw}).baseURL(); err == nil {
			t.Errorf("accepted invalid site URL %q", raw)
		}
	}
	cfg := OpenGraphConfig{SiteURL: "https://example.com"}
	base, err := cfg.baseURL()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildOpenGraph(base, cfg, OpenGraphImage{Image: "javascript:alert(1)"}, "/"); err == nil {
		t.Fatal("accepted non-web image URL")
	}
	metadata, err := buildOpenGraph(base, cfg, OpenGraphImage{}, "/")
	if err != nil || metadata != nil {
		t.Fatal("generated an incomplete share card without an image")
	}
}

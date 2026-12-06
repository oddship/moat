package main

import (
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/styles"
)

// Page represents a single markdown page.
type Page struct {
	RelPath     string      // Relative path from source root, e.g. "guide/02-agents.md"
	Frontmatter Frontmatter // Parsed YAML frontmatter
	Body        []byte      // Markdown body (without frontmatter)
	HTML        []byte      // Rendered HTML (set after shortcode + markdown processing)
	Markdown    []byte      // Published Markdown, including expanded shortcode HTML
}

// PageMeta is a lightweight page summary available to templates and shortcodes.
type PageMeta struct {
	Title       string
	Description string
	URL         string
	Date        string
	Extra       map[string]any
	Section     string // Top-level directory, e.g. "guide" (empty for root pages)
}

// TemplateData is passed to the layout template.
type TemplateData struct {
	UIEnabled      bool
	UIAssetBase    string
	UIStylesheet   string
	UIScript       string
	Title          string
	Description    string
	OpenGraph      *OpenGraphMetadata
	Date           string // Page date from frontmatter (raw string, e.g. "2026-03-18 14:30")
	Content        template.HTML
	Nav            template.HTML
	Footer         template.HTML
	CurrentPath    string
	SiteName       string
	BasePath       string
	Logo           string          // Path to logo image (relative to BasePath)
	LogoInline     template.HTML   // Inlined SVG content (set when logo is .svg)
	Favicon        string          // Path to favicon (relative to BasePath)
	SearchEnabled  bool            // Whether built-in search UI should render
	FeedEnabled    bool            // Whether RSS feed is enabled
	MarkdownURL    string          // Published Markdown URL (empty when agents are disabled)
	LLMsURL        string          // Static documentation catalog URL
	TopNav         []LinkConfig    // Top navigation links
	TopNavMore     []LinkConfig    // Dropdown items under More
	CurrentVersion string          // Selected title in the optional version picker
	Versions       []VersionConfig // Independently built versions of this site
	Extra          map[string]any  // Per-page extra frontmatter
	Site           map[string]any  // Site-level extra from config.toml [extra]
	Pages          []PageMeta      // All non-draft pages (sorted by date desc, then title)
}

// Build reads markdown from src, renders HTML, and writes to dst.
func Build(src, dst string, cfg Config) error {
	if err := cfg.validateUI(); err != nil {
		return err
	}
	if err := cfg.validateVersions(); err != nil {
		return err
	}
	openGraphBase, err := cfg.OpenGraph.baseURL()
	if err != nil {
		return err
	}
	src, err = filepath.Abs(src)
	if err != nil {
		return fmt.Errorf("resolving source directory: %w", err)
	}
	dst, err = filepath.Abs(dst)
	if err != nil {
		return fmt.Errorf("resolving output directory: %w", err)
	}
	if err := validateOutputDirs(src, dst); err != nil {
		return err
	}

	basePath := strings.TrimRight(cfg.BasePath, "/")
	siteName := cfg.SiteName
	searchEnabled := cfg.SearchEnabled()
	if siteName == "" {
		siteName = "Site"
	}

	// Load layout templates (base + named variants)
	layouts, err := loadLayouts(src)
	if err != nil {
		return err
	}

	// Load shortcode templates
	shortcodes, err := loadShortcodes(src)
	if err != nil {
		return err
	}

	// Discover and parse markdown files
	var pages []Page
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		name := d.Name()
		if strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if d.IsDir() || !strings.HasSuffix(name, ".md") {
			return nil
		}

		relPath, _ := filepath.Rel(src, path)
		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading %s: %w", relPath, err)
		}

		fm, body := ParseFrontmatter(content)

		// Skip draft pages
		if fm.Draft {
			fmt.Printf("  Skipping draft: %s\n", relPath)
			return nil
		}

		// Warn on malformed dates
		if fm.Date != "" {
			if _, ok := ParseDate(fm.Date); !ok {
				fmt.Printf("  Warning: %s has invalid date %q (expected YYYY-MM-DD or YYYY-MM-DD HH:MM:SS)\n", relPath, fm.Date)
			}
		}

		// Body stored raw — shortcodes processed per-page during render
		pages = append(pages, Page{
			RelPath:     relPath,
			Frontmatter: fm,
			Body:        body,
		})
		return nil
	})
	if err != nil {
		return fmt.Errorf("walking source: %w", err)
	}

	fmt.Printf("Found %d pages\n", len(pages))
	for _, page := range pages {
		if _, err := outputPathFromURL(dst, pageURL(page)); err != nil {
			return fmt.Errorf("writing %s: %w", page.RelPath, err)
		}
	}
	if err := cleanOutputDir(dst); err != nil {
		return err
	}

	// Build navigation
	nav := BuildNav(pages)

	// Build wikilink resolver from discovered pages
	wikiResolver := newPageResolver(pages, basePath)

	// Build page metadata list for templates and shortcodes
	allPages := buildPageMeta(pages, basePath)

	// Generate syntax highlighting CSS
	if err := writeSyntaxCSS(dst, cfg.Highlight); err != nil {
		return fmt.Errorf("writing syntax CSS: %w", err)
	}

	// Read inline SVG logo if configured
	var logoInline template.HTML
	if cfg.Logo != "" && strings.HasSuffix(strings.ToLower(cfg.Logo), ".svg") {
		logoPath := filepath.Join(src, cfg.Logo)
		if data, err := os.ReadFile(logoPath); err == nil {
			logoInline = template.HTML(data)
		}
	}

	footer, err := buildFooter(cfg)
	if err != nil {
		return fmt.Errorf("building footer: %w", err)
	}

	// Render each page
	for i, page := range pages {
		currentPath := pageURL(page)
		prefixedPath := basePath + currentPath
		outPath, err := outputPathFromURL(dst, currentPath)
		if err != nil {
			return fmt.Errorf("writing %s: %w", page.RelPath, err)
		}

		navHTML := RenderNav(nav, prefixedPath, basePath, cfg.Links)

		title := page.Frontmatter.Title
		if title == "" {
			title = TitleFromFilename(filepath.Base(page.RelPath))
		}

		openGraph, err := buildOpenGraph(openGraphBase, cfg.OpenGraph, page.Frontmatter.OpenGraph, currentPath)
		if err != nil {
			return fmt.Errorf("building Open Graph metadata for %s: %w", page.RelPath, err)
		}

		data := TemplateData{
			UIEnabled:      cfg.UIEnabled(),
			UIAssetBase:    cfg.UIAssetBase(),
			UIStylesheet:   cfg.UIStylesheet(),
			UIScript:       cfg.UIScript(),
			CurrentVersion: cfg.CurrentVersion,
			Versions:       cfg.Versions,
			Title:          title,
			Description:    page.Frontmatter.Description,
			OpenGraph:      openGraph,
			Date:           page.Frontmatter.Date,
			Nav:            template.HTML(navHTML),
			Footer:         footer,
			CurrentPath:    prefixedPath,
			SiteName:       siteName,
			BasePath:       basePath,
			Logo:           cfg.Logo,
			LogoInline:     logoInline,
			Favicon:        cfg.Favicon,
			SearchEnabled:  searchEnabled,
			FeedEnabled:    cfg.FeedEnabled(),
			TopNav:         cfg.TopNav,
			TopNavMore:     cfg.TopNavMore,
			Extra:          page.Frontmatter.Extra,
			Site:           cfg.Extra,
			Pages:          allPages,
		}
		if cfg.AgentsEnabled() {
			data.MarkdownURL = prefixedPath + "index.md"
			data.LLMsURL = siteURL(basePath, "llms.txt")
		}

		// Process shortcodes in markdown source (before markdown rendering)
		body, err := shortcodes.ProcessShortcodes(page.Body, &data, wikiResolver)
		if err != nil {
			return fmt.Errorf("processing shortcodes in %s: %w", page.RelPath, err)
		}

		// Render markdown to HTML (with wiki link resolution)
		html, err := RenderMarkdownWithResolver(body, wikiResolver)
		if err != nil {
			return fmt.Errorf("rendering %s: %w", page.RelPath, err)
		}
		pages[i].HTML = html
		data.Content = template.HTML(html)
		if cfg.AgentsEnabled() {
			pages[i].Markdown = exportMarkdown(body, wikiResolver)
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				return fmt.Errorf("writing Markdown for %s: %w", page.RelPath, err)
			}
			if err := os.WriteFile(filepath.Join(filepath.Dir(outPath), "index.md"), pages[i].Markdown, 0o644); err != nil {
				return fmt.Errorf("writing Markdown for %s: %w", page.RelPath, err)
			}
		}

		// Pick layout: frontmatter "layout: name" → _layout.name.html, default → _layout.html
		layoutName := page.Frontmatter.Layout
		tmpl, ok := layouts[layoutName]
		if !ok {
			if layoutName == "" {
				return fmt.Errorf("missing default layout _layout.html")
			}
			return fmt.Errorf("page %s requests layout %q but _layout.%s.html not found", page.RelPath, layoutName, layoutName)
		}

		if err := renderToFile(tmpl, data, outPath); err != nil {
			return fmt.Errorf("writing %s: %w", outPath, err)
		}
		fmt.Printf("  %s → %s\n", page.RelPath, outPath)
	}

	if cfg.AgentsEnabled() {
		if err := writeAgentCatalogs(dst, pages, cfg); err != nil {
			return fmt.Errorf("writing agent exports: %w", err)
		}
	}

	// Generate or remove the static search index (after rendering so page.HTML is populated)
	if searchEnabled {
		if err := writeSearchIndex(dst, buildSearchIndex(pages, basePath)); err != nil {
			return fmt.Errorf("writing search index: %w", err)
		}
		fmt.Printf("  Generated %s\n", searchIndexFilename)
	} else {
		if err := removeSearchIndex(dst); err != nil {
			return fmt.Errorf("removing search index: %w", err)
		}
		fmt.Printf("  Search disabled (%s skipped)\n", searchIndexFilename)
	}

	// Generate or remove the RSS feed (after rendering so page.HTML is populated)
	if cfg.FeedEnabled() {
		feed := buildFeed(pages, cfg)
		if err := writeFeed(dst, feed); err != nil {
			return fmt.Errorf("writing feed: %w", err)
		}
		fmt.Printf("  Generated %s\n", feedFilename)
	} else {
		if err := removeFeed(dst); err != nil {
			return fmt.Errorf("removing feed: %w", err)
		}
	}

	// Embedded public UI assets make default sites independent of a CDN.
	if cfg.UIEnabled() && cfg.UI.Assets != "cdn" {
		assets, err := fs.Sub(embeddedFS, "embed/_static")
		if err != nil {
			return fmt.Errorf("opening UI assets: %w", err)
		}
		if err := os.CopyFS(filepath.Join(dst, "_static"), assets); err != nil {
			return fmt.Errorf("copying UI assets: %w", err)
		}
	}

	// Copy _static directory
	staticSrc := filepath.Join(src, "_static")
	staticDst := filepath.Join(dst, "_static")
	if info, err := os.Stat(staticSrc); err == nil && info.IsDir() {
		if err := copyDir(staticSrc, staticDst); err != nil {
			return fmt.Errorf("copying _static: %w", err)
		}
		fmt.Printf("  Copied _static/\n")
	}

	fmt.Printf("Built %d pages → %s\n", len(pages), dst)
	return nil
}

// outputPathFromURL converts a URL path like "/guide/agents/" to a file path.
// The resulting path must remain inside dst, including for custom frontmatter URLs.
func outputPathFromURL(dst, urlPath string) (string, error) {
	p := strings.Trim(urlPath, "/")
	if p == "" {
		return filepath.Join(dst, "index.html"), nil
	}

	path := filepath.Join(dst, filepath.FromSlash(p), "index.html")
	dstAbs, err := filepath.Abs(dst)
	if err != nil {
		return "", fmt.Errorf("resolving output directory: %w", err)
	}
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolving output path: %w", err)
	}
	rel, err := filepath.Rel(dstAbs, pathAbs)
	if err != nil {
		return "", fmt.Errorf("checking output path: %w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("URL path %q escapes output directory", urlPath)
	}

	return pathAbs, nil
}

// validateOutputDirs ensures source and output are disjoint so cleaning the
// destination can never remove source files.
func validateOutputDirs(src, dst string) error {
	if isWithinDir(src, dst) || isWithinDir(dst, src) {
		return fmt.Errorf("source and output directories must be separate: %s and %s", src, dst)
	}
	return nil
}

// cleanOutputDir makes dst a clean build destination.
func cleanOutputDir(dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return fmt.Errorf("creating output directory: %w", err)
	}
	entries, err := os.ReadDir(dst)
	if err != nil {
		return fmt.Errorf("reading output directory: %w", err)
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dst, entry.Name())); err != nil {
			return fmt.Errorf("cleaning output directory: %w", err)
		}
	}
	return nil
}

func isWithinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func renderToFile(tmpl *template.Template, data TemplateData, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return tmpl.Execute(f, data)
}

func buildFooter(cfg Config) (template.HTML, error) {
	if cfg.FooterText != "" {
		text := cfg.FooterText
		if !cfg.DisableMoatCitation {
			text += " · built with [oddship/moat](https://github.com/oddship/moat)"
		}
		html, err := RenderMarkdown([]byte(text))
		if err != nil {
			return "", err
		}
		trimmed := strings.TrimSpace(string(html))
		trimmed = strings.TrimPrefix(trimmed, "<p>")
		trimmed = strings.TrimSuffix(trimmed, "</p>")
		return template.HTML(trimmed), nil
	}
	if footer, ok := cfg.Extra["footer"].(string); ok && footer != "" {
		return template.HTML(footer), nil
	}
	return "", nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relPath, _ := filepath.Rel(src, path)
		dstPath := filepath.Join(dst, relPath)

		if d.IsDir() {
			return os.MkdirAll(dstPath, 0o755)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dstPath, data, 0o644)
	})
}

// buildPageMeta creates a sorted list of PageMeta from all pages.
// Root index.md is excluded (matches nav behavior).
// Pages with dates sort reverse-chronologically first, then undated pages alphabetically.
func buildPageMeta(pages []Page, basePath string) []PageMeta {
	metas := make([]PageMeta, 0, len(pages))
	for _, p := range pages {
		if p.RelPath == "index.md" {
			continue
		}
		title := pageTitle(p)
		section := ""
		dir := filepath.Dir(p.RelPath)
		if dir != "." {
			parts := strings.SplitN(dir, string(filepath.Separator), 2)
			section = reNumPrefix.ReplaceAllString(parts[0], "")
		}
		metas = append(metas, PageMeta{
			Title:       title,
			Description: p.Frontmatter.Description,
			URL:         basePath + pageURL(p),
			Date:        p.Frontmatter.Date,
			Extra:       p.Frontmatter.Extra,
			Section:     section,
		})
	}

	sort.Slice(metas, func(i, j int) bool {
		if cmp := compareDatesDesc(metas[i].Date, metas[j].Date); cmp != 0 {
			return cmp < 0
		}
		return metas[i].Title < metas[j].Title
	})

	return metas
}

// writeSyntaxCSS generates a combined light/dark syntax highlighting stylesheet.
func writeSyntaxCSS(dst string, hl HighlightConfig) error {
	lightName := hl.Light
	if lightName == "" {
		lightName = "github"
	}
	darkName := hl.Dark
	if darkName == "" {
		darkName = "github-dark"
	}

	path := filepath.Join(dst, "_syntax.css")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	formatter := chromahtml.New(chromahtml.WithClasses(true))

	lightStyle := styles.Get(lightName)
	if lightStyle == nil {
		lightStyle = styles.Fallback
	}
	if err := formatter.WriteCSS(f, lightStyle); err != nil {
		return err
	}

	darkStyle := styles.Get(darkName)
	if darkStyle == nil {
		darkStyle = styles.Fallback
	}
	f.WriteString("\n/* Dark theme */\n")
	f.WriteString("[data-theme=\"dark\"] {\n")
	// Reset all chroma token colors to inherit from the dark base color.
	// This ensures tokens styled in the light theme but absent from the
	// dark theme (e.g. NameOther, Punctuation) don't keep their light colors.
	f.WriteString("  .chroma span { color: inherit; }\n")
	if err := writeScopedCSS(f, formatter, darkStyle); err != nil {
		return err
	}
	f.WriteString("}\n")

	fmt.Printf("  Generated _syntax.css (light: %s, dark: %s)\n", lightName, darkName)
	return nil
}

func writeScopedCSS(f *os.File, formatter *chromahtml.Formatter, style *chroma.Style) error {
	var buf strings.Builder
	if err := formatter.WriteCSS(&buf, style); err != nil {
		return err
	}
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.TrimSpace(line) != "" {
			f.WriteString("  " + line + "\n")
		}
	}
	return nil
}

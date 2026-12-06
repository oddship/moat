package main

import (
	"fmt"
	"net/url"
	"strings"
)

// OpenGraphConfig configures social previews for the built-in layouts.
type OpenGraphConfig struct {
	SiteURL  string `toml:"site_url"`
	Image    string `toml:"image"`
	ImageAlt string `toml:"image_alt"`
}

// OpenGraphImage can override the default image in a page's frontmatter.
type OpenGraphImage struct {
	Image    string `yaml:"image"`
	ImageAlt string `yaml:"image_alt"`
}

// OpenGraphMetadata contains resolved URLs for a page's social preview.
type OpenGraphMetadata struct {
	URL      string
	Image    string
	ImageAlt string
}

func (cfg OpenGraphConfig) baseURL() (*url.URL, error) {
	if cfg.SiteURL == "" {
		if cfg.Image != "" || cfg.ImageAlt != "" {
			return nil, fmt.Errorf("open_graph.site_url is required for the default share image")
		}
		return nil, nil
	}
	u, err := url.Parse(cfg.SiteURL)
	if err != nil || !isWebURL(u) || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("open_graph.site_url must be an absolute http(s) site URL without a query or fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	u.RawPath = ""
	return u, nil
}

func buildOpenGraph(base *url.URL, cfg OpenGraphConfig, override OpenGraphImage, pagePath string) (*OpenGraphMetadata, error) {
	if base == nil {
		return nil, nil
	}
	image, alt := cfg.Image, cfg.ImageAlt
	if override.Image != "" {
		image, alt = override.Image, override.ImageAlt
	}
	if image == "" {
		return nil, nil
	}

	ref, err := url.Parse(image)
	if err != nil || ref.Opaque != "" || ref.Path == "" {
		return nil, fmt.Errorf("open_graph.image must be an http(s) URL or a path to an image")
	}
	imageURL := base.ResolveReference(ref)
	if !isWebURL(imageURL) {
		return nil, fmt.Errorf("open_graph.image must be an http(s) URL or a path to an image")
	}

	pageURL := base.ResolveReference(&url.URL{Path: strings.TrimPrefix(pagePath, "/")})
	return &OpenGraphMetadata{URL: pageURL.String(), Image: imageURL.String(), ImageAlt: alt}, nil
}

func isWebURL(u *url.URL) bool {
	return (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}

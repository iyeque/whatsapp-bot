package browser

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
	"github.com/go-rod/rod/lib/launcher"
)

// Browser is a driver-agnostic minimal browser control surface. Implementations
// can be swapped (rod, playwright) without changing the tool layer that calls it.
type Browser interface {
	Navigate(ctx context.Context, url string) error
	Click(ctx context.Context, selector string) error
	Type(ctx context.Context, selector, text string) error
	Screenshot(ctx context.Context) (string, error) // returns base64 PNG
	Title(ctx context.Context) (string, error)
	Close()
}

// RodBrowser drives a persistent-Chromium instance via go-rod.
type RodBrowser struct {
	mu     sync.Mutex
	browser *rod.Browser
	page    *rod.Page
	profileDir string
}

// NewRod launches (or reuses) a persistent Chromium profile so cookies/sessions
// survive across calls. Set BROWSER_PROFILE to a writable dir; if empty, a
// temp dir is used. Set BROWSER_HEADLESS=0 to see the browser (human takeover).
func NewRod(profileDir string) (*RodBrowser, error) {
	if profileDir == "" {
		dir, err := os.MkdirTemp("", "maximus-browser-*")
		if err != nil {
			return nil, err
		}
		profileDir = dir
	}
	// PATH/args: allow BROWSER_CHROME to point at a specific binary.
	headless := os.Getenv("BROWSER_HEADLESS") != "0"
	opts := launcher.New().Headless(headless)
	if bin := os.Getenv("BROWSER_CHROME"); bin != "" {
		opts = launcher.New().Bin(bin).Headless(headless)
	}
	opts.Set("user-data-dir", profileDir)
	url, err := opts.Launch()
	if err != nil {
		return nil, fmt.Errorf("launch chromium: %v", err)
	}
	b := rod.New().ControlURL(url)
	if err := b.Connect(); err != nil {
		return nil, fmt.Errorf("connect to chromium: %w", err)
	}
	return &RodBrowser{browser: b, profileDir: profileDir}, nil
}

// page lazily opens a tab.
func (r *RodBrowser) pageHandle() (*rod.Page, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.page != nil {
		return r.page, nil
	}
	p, err := r.browser.Page(proto.TargetCreateTarget{})
	if err != nil {
		return nil, err
	}
	r.page = p
	return p, nil
}

func (r *RodBrowser) Navigate(ctx context.Context, url string) error {
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return fmt.Errorf("url must start with http:// or https://: %q", url)
	}
	p, err := r.pageHandle()
	if err != nil {
		return err
	}
	return p.Navigate(url)
}

func (r *RodBrowser) Click(ctx context.Context, selector string) error {
	p, err := r.pageHandle()
	if err != nil {
		return err
	}
	el := p.MustElement(selector)
	return el.Click(proto.InputMouseButtonLeft, 1)
}

func (r *RodBrowser) Type(ctx context.Context, selector, text string) error {
	p, err := r.pageHandle()
	if err != nil {
		return err
	}
	el := p.MustElement(selector)
	if err := el.Click(proto.InputMouseButtonLeft, 1); err != nil {
		return err
	}
	return el.Input(text)
}

func (r *RodBrowser) Screenshot(ctx context.Context) (string, error) {
	p, err := r.pageHandle()
	if err != nil {
		return "", err
	}
	raw, err := p.Screenshot(true, nil)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

func (r *RodBrowser) Title(ctx context.Context) (string, error) {
	p, err := r.pageHandle()
	if err != nil {
		return "", err
	}
	res, err := p.Eval("() => document.title")
	if err != nil {
		return "", err
	}
	return res.Value.Str(), nil
}

func (r *RodBrowser) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.page != nil {
		_ = r.page.Close()
		r.page = nil
	}
	if r.browser != nil {
		_ = r.browser.Close()
	}
}

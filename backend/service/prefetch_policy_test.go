package service

import (
	"context"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pichub/backend/model"
)

func TestUnlimitedSourceExceedsEightCapAndBalancesBranches(t *testing.T) {
	st, images, _, _ := newTestImageStore(t)
	settings, err := st.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.ProxyMode, settings.PoolSize, settings.MinResolution = true, 40, "0"
	if err := st.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateTags([]model.Tag{
		{ID: "horizontal", Name: "横屏", System: true},
		{ID: "vertical", Name: "竖屏", System: true},
		{ID: "square", Name: "方图", Exclusive: true},
	}); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		width, height := 4, 2
		switch r.URL.Query().Get("o") {
		case "v":
			width, height = 2, 4
		case "s":
			width, height = 4, 4
		}
		_ = png.Encode(w, image.NewRGBA(image.Rect(0, 0, width, height)))
	}))
	defer srv.Close()

	unlimited := addHealthSource(t, st, model.Source{
		Name: "pix-unlimited", URL: srv.URL, Enabled: true, Weight: 50, PrefetchUnlimited: true,
		Params: []model.QueryParam{
			{Key: "o", Value: "h", Weight: 50, Categories: []string{"horizontal"}},
			{Key: "o", Value: "v", Weight: 50, Categories: []string{"vertical"}},
			{Key: "o", Value: "s", Weight: 50, Categories: []string{"square"}},
		},
	})
	_ = addHealthSource(t, st, model.Source{
		Name: "other-square", URL: srv.URL + "?o=s", Enabled: true, Weight: 50, Categories: []string{"square"},
	})

	e := &Engine{
		store: st, imageStore: images, httpClient: srv.Client(),
		distPool: NewDistributionPool(), demandTracker: NewDemandTracker(), sourceDemand: NewSourceDemandTracker(),
	}

	// PoolSize=40, 3 tags => reserve = min(15, 40/3) = 13.
	// Pre-fill horizontal and vertical to 13 each (at reserve) and square to 13 (8 unlimited + 5 other)
	// => total 39? Let's use PoolSize=50 (reserve=15, unlimitedCap=15), pre-fill 15h+15v+15s = 45 (5 free slots),
	// with unlimited already at 8 square entries to simulate the old 8-item deadlock.
	settings.PoolSize = 50
	if err := st.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 15; i++ {
		e.distPool.Push(&PoolEntry{FileID: "h-" + string(rune('a'+i)), SourceID: 900, Categories: []string{"horizontal"}, Orientation: "horizontal"})
		e.distPool.Push(&PoolEntry{FileID: "v-" + string(rune('a'+i)), SourceID: 901, Categories: []string{"vertical"}, Orientation: "vertical"})
	}
	for i := 0; i < 8; i++ {
		e.distPool.Push(&PoolEntry{FileID: "s-" + string(rune('a'+i)), SourceID: unlimited.ID, Categories: []string{"square"}, Orientation: "square"})
	}
	for i := 0; i < 7; i++ {
		e.distPool.Push(&PoolEntry{FileID: "so-" + string(rune('a'+i)), SourceID: 902, Categories: []string{"square"}, Orientation: "square"})
	}

	before := e.distPool.SourceCounts()[unlimited.ID]
	now := time.Now()
	for step := 0; step < 8; step++ {
		e.replenishPoolAt(now.Add(time.Duration(step) * 2 * time.Second))
	}
	after := e.distPool.SourceCounts()[unlimited.ID]
	if after <= maxPoolPerSource || after <= before {
		t.Fatalf("unlimited source stayed capped at %d (before=%d), want > %d", after, before, maxPoolPerSource)
	}
	if after > unlimitedSourceCap(50) {
		t.Fatalf("unlimited source exceeded 30%% share cap: got %d, cap %d", after, unlimitedSourceCap(50))
	}
}

func TestPrefetchFailureExponentialBackoffAndReset(t *testing.T) {
	st, images, _, _ := newTestImageStore(t)
	settings, err := st.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.ProxyMode, settings.PoolSize = true, 4
	if err := st.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	src := addHealthSource(t, st, model.Source{Name: "broken", URL: srv.URL, Enabled: true, Weight: 1})
	e := &Engine{
		store: st, imageStore: images, httpClient: srv.Client(),
		distPool: NewDistributionPool(), demandTracker: NewDemandTracker(), sourceDemand: NewSourceDemandTracker(),
	}

	now := time.Now()
	e.replenishPoolAt(now)
	e.replenishMu.Lock()
	fails := e.prefetchFailures[src.ID]
	until := e.prefetchCooldown["source:"+strings.TrimSpace("1")]
	e.replenishMu.Unlock()
	if fails != 1 {
		t.Fatalf("prefetchFailures=%d, want 1", fails)
	}
	if remaining := time.Until(until); remaining < 50*time.Second {
		t.Fatalf("first failure backoff too short: %v", remaining)
	}

	// Verify escalation durations.
	if prefetchFailureBackoff(2) != 3*time.Minute || prefetchFailureBackoff(3) != 5*time.Minute || prefetchFailureBackoff(4) != 15*time.Minute {
		t.Fatalf("unexpected backoff schedule: %v %v %v", prefetchFailureBackoff(2), prefetchFailureBackoff(3), prefetchFailureBackoff(4))
	}

	e.ResetSourcePrefetchBackoff(src.ID)
	e.replenishMu.Lock()
	_, hasFail := e.prefetchFailures[src.ID]
	_, hasCool := e.prefetchCooldown["source:1"]
	e.replenishMu.Unlock()
	if hasFail || hasCool {
		t.Fatalf("ResetSourcePrefetchBackoff did not clear state: fail=%v cool=%v", hasFail, hasCool)
	}
}

func TestAdaptivePrefetchAlternatesDesktopAndMobileUA(t *testing.T) {
	st, images, _, _ := newTestImageStore(t)
	settings, err := st.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.ProxyMode, settings.PoolSize, settings.MinResolution = true, 10, "0"
	if err := st.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateTags([]model.Tag{{ID: "adaptive", Name: "自适应", System: true}}); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		width, height := 4, 2
		if detectOrientationFromUA(r.Header.Get("User-Agent")) == "vertical" {
			width, height = 2, 4
		}
		_ = png.Encode(w, image.NewRGBA(image.Rect(0, 0, width, height)))
	}))
	defer srv.Close()

	_ = addHealthSource(t, st, model.Source{
		Name: "native-adaptive", URL: srv.URL, Enabled: true, Weight: 10,
		Categories: []string{"adaptive"}, PrefetchUnlimited: true,
	})
	e := &Engine{
		store: st, imageStore: images, httpClient: srv.Client(),
		distPool: NewDistributionPool(), demandTracker: NewDemandTracker(), sourceDemand: NewSourceDemandTracker(),
	}

	now := time.Now()
	for i := 0; i < 4; i++ {
		e.replenishPoolAt(now.Add(time.Duration(i) * 2 * time.Second))
	}
	horiz, vert := e.distPool.AdaptiveOrientationCounts()
	if horiz != 2 || vert != 2 {
		t.Fatalf("adaptive pool should balance orientations, got horizontal=%d vertical=%d", horiz, vert)
	}
}

func TestFilterRequestSourcesExcludesConflictingDirectionOnMultiTag(t *testing.T) {
	tags := []model.Tag{
		{ID: "horizontal", System: true},
		{ID: "vertical", System: true},
		{ID: "adaptive", System: true},
		{ID: "square", Exclusive: true},
		{ID: "r18", Exclusive: true},
	}
	sources := []model.Source{{
		ID: 41, Name: "pix", URL: "https://pix.example/random", Enabled: true, Weight: 50,
		Params: []model.QueryParam{
			{Key: "orientation", Value: "landscape", Weight: 50, Categories: []string{"horizontal"}},
			{Key: "orientation", Value: "portrait", Weight: 50, Categories: []string{"vertical"}},
			{Key: "orientation", Value: "square", Weight: 50, Categories: []string{"square"}},
			{Key: "r18", Value: "1", Weight: 50, Categories: []string{"r18"}},
		},
	}}

	allTags := []string{"horizontal", "vertical", "adaptive", "r18", "square", "__uncategorized__"}
	got := filterRequestSources(sources, allTags, tags, "vertical")
	for _, c := range got {
		if hasCategory(c.Categories, "horizontal") || hasCategory(c.Categories, "square") {
			t.Fatalf("conflicting direction branch should be excluded for vertical request: %+v", c)
		}
	}
	if len(got) != 3 { // portrait, r18, base (__uncategorized__)
		t.Fatalf("got %d candidates (%+v), want 3", len(got), got)
	}
}

func TestPooledDirectionalBranchRejectsWrongOrientation(t *testing.T) {
	_, images, _, _ := newTestImageStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_ = png.Encode(w, image.NewRGBA(image.Rect(0, 0, 2, 4))) // vertical
	}))
	defer srv.Close()

	if _, err := images.DownloadAndStore(srv.URL, srv.URL, 1, "h-branch", []string{"horizontal"}, nil, true); err == nil {
		t.Fatal("horizontal pooled branch accepted vertical image")
	}
	if _, err := images.DownloadAndStore(srv.URL, srv.URL, 1, "v-branch", []string{"vertical"}, nil, true); err != nil {
		t.Fatalf("vertical pooled branch rejected vertical image: %v", err)
	}
	if _, err := images.DownloadAndStore(srv.URL, srv.URL, 1, "adaptive-branch", []string{"adaptive"}, nil, true); err != nil {
		t.Fatalf("adaptive pooled branch rejected vertical image: %v", err)
	}
}

func TestPurgeSourcePoolAndTrimPool(t *testing.T) {
	st, images, _, upstream := newTestImageStore(t)
	s1 := addHealthSource(t, st, model.Source{Name: "s1", URL: upstream.URL, Enabled: true})
	s2 := addHealthSource(t, st, model.Source{Name: "s2", URL: upstream.URL, Enabled: true})

	e := &Engine{
		store: st, imageStore: images, httpClient: upstream.Client(),
		distPool: NewDistributionPool(), demandTracker: NewDemandTracker(), sourceDemand: NewSourceDemandTracker(),
	}
	for _, src := range []model.Source{s1, s1, s2, s2} {
		img, err := images.DownloadAndStore(upstream.URL, upstream.URL, src.ID, src.Name, nil, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		e.distPool.Push(&PoolEntry{FileID: img.FileID, ImageID: img.ID, SourceID: src.ID, SourceName: src.Name})
	}

	e.PurgeSourcePool(s1.ID)
	if e.distPool.SourceCounts()[s1.ID] != 0 || e.distPool.SourceCounts()[s2.ID] != 2 {
		t.Fatalf("PurgeSourcePool failed: %v", e.distPool.SourceCounts())
	}
	live, err := st.GetPooledFileIDSet()
	if err != nil || len(live) != 2 {
		t.Fatalf("DB pooled count after purge=%d err=%v, want 2", len(live), err)
	}

	e.TrimPool(1)
	if e.distPool.Size() != 1 {
		t.Fatalf("TrimPool size=%d, want 1", e.distPool.Size())
	}
	live, err = st.GetPooledFileIDSet()
	if err != nil || len(live) != 1 {
		t.Fatalf("DB pooled count after trim=%d err=%v, want 1", len(live), err)
	}
	_ = context.Background()
}

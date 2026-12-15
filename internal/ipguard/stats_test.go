package ipguard

import (
	"net/http/httptest"
	"testing"
)

func TestStatsLimitedIPs(t *testing.T) {
	s := NewStats(16)
	r := httptest.NewRequest("GET", "/vod/test", nil)

	// 与中间件一致：每个请求先 Record（放行），被限速的再 RecordRateLimited。
	// 1.2.3.4：5 个请求，其中 3 个被限速 → Requests 5，Limited 3。
	a := Decision{Allow: true, Reason: ReasonCountry, IP: "1.2.3.4", Country: "HK"}
	for i := 0; i < 5; i++ {
		s.Record(a, r)
		if i < 3 {
			s.RecordRateLimited(a, r)
		}
	}
	// 5.6.7.8：2 个请求，其中 1 个被限速 → Requests 2，Limited 1。
	b := Decision{Allow: true, Reason: ReasonCountry, IP: "5.6.7.8", Country: "US"}
	for i := 0; i < 2; i++ {
		s.Record(b, r)
		if i < 1 {
			s.RecordRateLimited(b, r)
		}
	}

	got := s.LimitedIPs(0)
	if len(got) != 2 {
		t.Fatalf("LimitedIPs(0) len = %d, want 2: %+v", len(got), got)
	}
	first := got[0]
	if first.IP != "1.2.3.4" || first.Requests != 5 || first.Limited != 3 ||
		first.Subnet != "1.2.3.0/24" || first.Country != "HK" {
		t.Fatalf("first = %+v", first)
	}
	if first.First.IsZero() || first.Last.Before(first.First) {
		t.Fatalf("first times: First=%v Last=%v", first.First, first.Last)
	}
	second := got[1]
	if second.IP != "5.6.7.8" || second.Requests != 2 || second.Limited != 1 || second.Subnet != "5.6.7.0/24" {
		t.Fatalf("second = %+v", second)
	}
	for _, e := range got {
		if e.Requests < e.Limited {
			t.Fatalf("Requests < Limited: %+v", e)
		}
	}

	if got := s.LimitedIPs(1); len(got) != 1 || got[0].IP != "1.2.3.4" {
		t.Fatalf("LimitedIPs(1) = %+v", got)
	}
	if rl := s.Snapshot().RateLimited; rl != 4 {
		t.Fatalf("RateLimited = %d, want 4", rl)
	}
}

func TestStatsLimitedLookup(t *testing.T) {
	s := NewStats(16)
	r := httptest.NewRequest("GET", "/", nil)

	a := Decision{Allow: true, Reason: ReasonCountry, IP: "1.2.3.4", Country: "HK"}
	for i := 0; i < 4; i++ {
		s.Record(a, r)
		if i < 2 {
			s.RecordRateLimited(a, r)
		}
	}
	plain := Decision{Allow: true, Reason: ReasonCountry, IP: "5.6.7.8", Country: "US"}
	s.Record(plain, r)

	got := s.LimitedLookup([]string{"1.2.3.4", "5.6.7.8", "9.9.9.9"})
	if len(got) != 1 {
		t.Fatalf("LimitedLookup len = %d, want 1: %+v", len(got), got)
	}
	e, ok := got["1.2.3.4"]
	if !ok {
		t.Fatalf("1.2.3.4 missing: %+v", got)
	}
	if e.Limited != 2 || e.Requests != 4 || e.Last.IsZero() || e.Last.Before(e.First) {
		t.Fatalf("1.2.3.4 = %+v", e)
	}
	if _, ok := got["5.6.7.8"]; ok {
		t.Fatalf("non-limited IP present: %+v", got)
	}
	if _, ok := got["9.9.9.9"]; ok {
		t.Fatalf("unknown IP present: %+v", got)
	}
	if got := s.LimitedLookup(nil); len(got) != 0 {
		t.Fatalf("LimitedLookup(nil) = %+v", got)
	}
}

func TestStatsRecentExcludesRateLimited(t *testing.T) {
	s := NewStats(16)
	r := httptest.NewRequest("GET", "/", nil)

	ok := Decision{Allow: true, Reason: ReasonCountry, IP: "1.2.3.4", Country: "HK"}
	for i := 0; i < 3; i++ {
		s.Record(ok, r)
		s.RecordRateLimited(ok, r)
	}
	s.Record(Decision{Allow: false, Reason: ReasonDenied, IP: "9.9.9.9", Country: "RU"}, r)

	recent := s.Recent(0)
	if len(recent) != 1 {
		t.Fatalf("Recent(0) len = %d, want 1: %+v", len(recent), recent)
	}
	if recent[0].Reason != ReasonDenied || recent[0].IP != "9.9.9.9" {
		t.Fatalf("Recent[0] = %+v", recent[0])
	}
}

func TestStatsRecentCapturesReferer(t *testing.T) {
	s := NewStats(16)

	withRef := httptest.NewRequest("GET", "/vod/a", nil)
	withRef.Header.Set("Referer", "https://example.com/from?q=1")
	s.Record(Decision{Allow: false, Reason: ReasonDenied, IP: "1.1.1.1", Country: "US", UA: "bot"}, withRef)

	empty := httptest.NewRequest("GET", "/vod/b", nil)
	s.Record(Decision{Allow: false, Reason: ReasonBlacklist, IP: "2.2.2.2", Country: "RU", UA: "x"}, empty)

	recent := s.Recent(0)
	if len(recent) != 2 {
		t.Fatalf("Recent len = %d, want 2: %+v", len(recent), recent)
	}
	// 新的在前：empty 后写入
	if recent[0].Referer != "" || recent[0].IP != "2.2.2.2" {
		t.Fatalf("empty referer entry = %+v", recent[0])
	}
	if recent[1].Referer != "https://example.com/from?q=1" || recent[1].IP != "1.1.1.1" {
		t.Fatalf("with referer entry = %+v", recent[1])
	}
}

func TestStatsResetClearsLimited(t *testing.T) {
	s := NewStats(16)
	r := httptest.NewRequest("GET", "/", nil)
	d := Decision{Allow: true, Reason: ReasonCountry, IP: "1.2.3.4", Country: "HK"}
	s.Record(d, r)
	s.RecordRateLimited(d, r)
	if got := s.LimitedIPs(0); len(got) != 1 {
		t.Fatalf("before Reset LimitedIPs len = %d, want 1", len(got))
	}

	s.Reset()
	if got := s.LimitedIPs(0); len(got) != 0 {
		t.Fatalf("after Reset LimitedIPs = %+v, want empty", got)
	}
	if rl := s.Snapshot().RateLimited; rl != 0 {
		t.Fatalf("after Reset RateLimited = %d", rl)
	}
}

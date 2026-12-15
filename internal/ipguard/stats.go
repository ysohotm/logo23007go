package ipguard

import (
	"net/http"
	"sort"
	"sync"
	"time"
)

type BlockedEntry struct {
	Time    time.Time `json:"time"`
	IP      string    `json:"ip"`
	Country string    `json:"country"`
	UA      string    `json:"ua"`
	Referer string    `json:"referer"` // HTTP Referer；空表示无来路
	Method  string    `json:"method"`
	Host    string    `json:"host"`
	Path    string    `json:"path"`
	// Reason: denied（403）/ blacklist（403 黑名单）。限速（503）按 IP 汇总，见 LimitedIPs。
	Reason string `json:"reason"`
}

type CountryCount struct {
	Country string `json:"country"`
	Count   int64  `json:"count"`
}

type StatsSnapshot struct {
	Since            time.Time        `json:"since"`
	Allowed          map[string]int64 `json:"allowed"`
	Blocked          int64            `json:"blocked"`
	BlockedCountries []CountryCount   `json:"blocked_countries"`
	Blacklisted      int64            `json:"blacklisted"`
	RateLimited      int64            `json:"rate_limited"`
}

// LimitedIP 是统计起点以来某个 IP 的限速汇总。
type LimitedIP struct {
	IP       string    `json:"ip"`
	Country  string    `json:"country"`
	Subnet   string    `json:"subnet"`
	Requests int64     `json:"requests"` // 统计起点以来该 IP 的总请求数（放行+拦截+限速）
	Limited  int64     `json:"limited"`  // 其中被限速（503）的次数
	First    time.Time `json:"first"`    // 第一次被限速
	Last     time.Time `json:"last"`     // 最近一次被限速
}

// maxTrackedIPs 限制按 IP 计数的 map 大小，满了只累加已有 IP。
const maxTrackedIPs = 100000

// Stats 进程内计数与最近拦截环形缓冲；重启清零。
type Stats struct {
	mu          sync.Mutex
	since       time.Time
	allowed     map[string]int64
	blocked     int64
	blacklisted int64
	rateLimited int64
	byCountry   map[string]int64
	ipReq       map[string]int64
	limited     map[string]*LimitedIP
	ring        []BlockedEntry
	next        int
	full        bool
}

func NewStats(capacity int) *Stats {
	s := &Stats{ring: make([]BlockedEntry, capacity)}
	s.Reset()
	return s
}

func (s *Stats) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.since = time.Now()
	s.allowed = map[string]int64{}
	s.blocked = 0
	s.blacklisted = 0
	s.rateLimited = 0
	s.byCountry = map[string]int64{}
	s.ipReq = map[string]int64{}
	s.limited = map[string]*LimitedIP{}
	s.next, s.full = 0, false
	clear(s.ring)
}

func (s *Stats) Record(d Decision, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.IP != "" {
		if _, ok := s.ipReq[d.IP]; ok || len(s.ipReq) < maxTrackedIPs {
			s.ipReq[d.IP]++
		}
	}
	if d.Allow {
		s.allowed[d.Reason]++
		return
	}
	s.blocked++
	if d.Reason == ReasonBlacklist {
		s.blacklisted++
	}
	country := d.Country
	if country == "" {
		country = "-"
	}
	s.byCountry[country]++
	s.push(d, r, d.Reason)
}

// RecordRateLimited 记录被限速的请求；该请求已由 Record 计入 allowed，这里不计 blocked。
// 503 不进环形缓冲（只留 403），按 IP 汇总到 limited。
func (s *Stats) RecordRateLimited(d Decision, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rateLimited++
	if d.IP == "" {
		return
	}
	now := time.Now()
	e, ok := s.limited[d.IP]
	if !ok {
		if len(s.limited) >= maxTrackedIPs {
			return
		}
		subnet, _ := subnetKey(d.IP)
		e = &LimitedIP{IP: d.IP, Subnet: subnet, First: now}
		s.limited[d.IP] = e
	}
	e.Limited++
	e.Last = now
	if d.Country != "" {
		e.Country = d.Country
	}
}

// LimitedIPs 返回被限速 IP 汇总，按限速次数、最近时间倒序；limit<=0 返回全部。
func (s *Stats) LimitedIPs(limit int) []LimitedIP {
	s.mu.Lock()
	out := make([]LimitedIP, 0, len(s.limited))
	for ip, e := range s.limited {
		v := *e
		v.Requests = s.ipReq[ip]
		if v.Requests < v.Limited {
			v.Requests = v.Limited
		}
		out = append(out, v)
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Limited != out[j].Limited {
			return out[i].Limited > out[j].Limited
		}
		if !out[i].Last.Equal(out[j].Last) {
			return out[i].Last.After(out[j].Last)
		}
		return out[i].IP < out[j].IP
	})
	if limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	return out
}

// LimitedLookup 返回给定 IP 中有限速记录的汇总（拷贝），用于前端按 IP 显示累计限速。
func (s *Stats) LimitedLookup(ips []string) map[string]LimitedIP {
	out := make(map[string]LimitedIP)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ip := range ips {
		e, ok := s.limited[ip]
		if !ok {
			continue
		}
		v := *e
		v.Requests = s.ipReq[ip]
		if v.Requests < v.Limited {
			v.Requests = v.Limited
		}
		out[ip] = v
	}
	return out
}

// push 需持有 s.mu。
func (s *Stats) push(d Decision, r *http.Request, reason string) {
	ua := d.UA
	if len(ua) > 300 {
		ua = ua[:300]
	}
	referer := r.Referer()
	if len(referer) > 500 {
		referer = referer[:500]
	}
	path := r.URL.RequestURI()
	if len(path) > 500 {
		path = path[:500]
	}
	s.ring[s.next] = BlockedEntry{
		Time: time.Now(), IP: d.IP, Country: d.Country, UA: ua, Referer: referer,
		Method: r.Method, Host: r.Host, Path: path, Reason: reason,
	}
	s.next = (s.next + 1) % len(s.ring)
	if s.next == 0 {
		s.full = true
	}
}

func (s *Stats) Snapshot() StatsSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	allowed := make(map[string]int64, len(s.allowed))
	for k, v := range s.allowed {
		allowed[k] = v
	}
	countries := make([]CountryCount, 0, len(s.byCountry))
	for k, v := range s.byCountry {
		countries = append(countries, CountryCount{k, v})
	}
	sort.Slice(countries, func(i, j int) bool {
		if countries[i].Count != countries[j].Count {
			return countries[i].Count > countries[j].Count
		}
		return countries[i].Country < countries[j].Country
	})
	return StatsSnapshot{
		Since: s.since, Allowed: allowed, Blocked: s.blocked,
		BlockedCountries: countries, Blacklisted: s.blacklisted, RateLimited: s.rateLimited,
	}
}

// Recent 返回最近的拦截记录，新的在前。
func (s *Stats) Recent(limit int) []BlockedEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.next
	if s.full {
		n = len(s.ring)
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]BlockedEntry, 0, limit)
	for i := 1; i <= limit; i++ {
		out = append(out, s.ring[(s.next-i+len(s.ring))%len(s.ring)])
	}
	return out
}

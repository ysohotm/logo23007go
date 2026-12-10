package ipguard

import (
	"sort"
	"sync"
	"time"
)

const (
	freqBucketSec        = 10
	freqBuckets          = 30 // 5 分钟
	freqMaxKeysPerBucket = 50000
)

// IPFreq 是某 IP 近 1/5 分钟的访问与限速情况；Window 等字段由 Guard 填充。
type IPFreq struct {
	IP           string    `json:"ip"`
	Country      string    `json:"country"`
	Subnet       string    `json:"subnet"`
	Last1m       int64     `json:"last_1m"`
	Last5m       int64     `json:"last_5m"`
	Rej1m        int64     `json:"rej_1m"` // 被限速（503）
	Rej5m        int64     `json:"rej_5m"`
	Blocked5m    int64     `json:"blocked_5m"` // 403
	RejTotal     int64     `json:"rej_total"`  // 统计起点以来被限速
	LastRej      time.Time `json:"last_rej"`
	Window       int       `json:"window"`        // 当前 IP 限速窗口内计数（估算）
	SubnetWindow int       `json:"subnet_window"` // 当前网段限速窗口内计数（估算）
}

type IPFreqView struct {
	Now             time.Time `json:"now"`
	WindowSec       int       `json:"window_sec"` // IP 限速窗口；0 表示未按 IP 限速
	Max             int       `json:"max"`
	SubnetWindowSec int       `json:"subnet_window_sec"` // 0 表示网段限速未开
	SubnetMax       int       `json:"subnet_max"`
	IPs             []IPFreq  `json:"ips"`
	IPN             int       `json:"ip_n"` // 近 5 分钟有访问的 IP 总数
}

type freqCell struct {
	req, rej, blk int64
	country       string
}

// freqBucket 是 10 秒桶；start 为对齐后的 unix 秒，0 表示未用过。
type freqBucket struct {
	start int64
	ips   map[string]*freqCell
}

// FreqTracker 按 10 秒桶环形记录每 IP 访问数，覆盖近 5 分钟。
type FreqTracker struct {
	mu      sync.Mutex
	buckets [freqBuckets]freqBucket
}

func NewFreqTracker() *FreqTracker { return &FreqTracker{} }

// freqAlign 返回 now 所在 10 秒桶的起点（unix 秒）。
func freqAlign(now time.Time) int64 {
	s := now.Unix()
	return s - freqMod(s, freqBucketSec)
}

func freqMod(a, b int64) int64 {
	m := a % b
	if m < 0 {
		m += b
	}
	return m
}

// Record 记一次访问；所有结果都计入请求数，限速另计 rej，拒绝/黑名单另计 blk。O(1)。
func (f *FreqTracker) Record(now time.Time, ip, country, outcome string) {
	if ip == "" {
		return
	}
	start := freqAlign(now)
	idx := freqMod(start/freqBucketSec, freqBuckets)
	f.mu.Lock()
	defer f.mu.Unlock()
	b := &f.buckets[idx]
	if b.start != start || b.ips == nil {
		b.start = start
		b.ips = make(map[string]*freqCell)
	}
	c := b.ips[ip]
	if c == nil {
		if len(b.ips) >= freqMaxKeysPerBucket {
			return
		}
		c = &freqCell{}
		b.ips[ip] = c
	}
	c.req++
	switch outcome {
	case ReasonRateLimit:
		c.rej++
	case ReasonDenied, ReasonBlacklist:
		c.blk++
	}
	if country != "" {
		c.country = country
	}
}

// Top 合并近 5 分钟的桶，按 Last5m 降序（再按 IP 升序）取前 limit 个；返回总 IP 数。
// 设当前桶起点为 A：5 分钟取起点在 [A-290, A] 的 30 个桶，1 分钟取 [A-50, A] 的 6 个桶（均含当前桶）。
func (f *FreqTracker) Top(now time.Time, limit int) ([]IPFreq, int) {
	a := freqAlign(now)
	lo5 := a - (freqBuckets-1)*freqBucketSec
	lo1 := a - 5*freqBucketSec
	agg := make(map[string]*IPFreq)
	cst := make(map[string]int64) // 国家所取桶的起点，保留最新
	f.mu.Lock()
	for i := range f.buckets {
		b := &f.buckets[i]
		if b.ips == nil || b.start < lo5 || b.start > a {
			continue
		}
		in1 := b.start >= lo1
		for ip, c := range b.ips {
			e := agg[ip]
			if e == nil {
				e = &IPFreq{IP: ip}
				agg[ip] = e
			}
			e.Last5m += c.req
			e.Rej5m += c.rej
			e.Blocked5m += c.blk
			if in1 {
				e.Last1m += c.req
				e.Rej1m += c.rej
			}
			if c.country != "" && (e.Country == "" || b.start > cst[ip]) {
				e.Country = c.country
				cst[ip] = b.start
			}
		}
	}
	f.mu.Unlock()

	out := make([]IPFreq, 0, len(agg))
	for _, e := range agg {
		if s, ok := subnetKey(e.IP); ok {
			e.Subnet = s
		}
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Last5m != out[j].Last5m {
			return out[i].Last5m > out[j].Last5m
		}
		return out[i].IP < out[j].IP
	})
	total := len(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, total
}

// Reset 清空所有桶。
func (f *FreqTracker) Reset() {
	f.mu.Lock()
	f.buckets = [freqBuckets]freqBucket{}
	f.mu.Unlock()
}

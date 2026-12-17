// Package geoip 提供 IP 位置 + 运营商 / ASN 查询（ip2region xdb，与 p2650xs floodctl 同源）。
package geoip

import (
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lionsoul2014/ip2region/binding/golang/xdb"
)

const (
	cacheTTL = 30 * time.Minute
	cacheCap = 100000
	unknown  = "未知"
)

// Info 是一次 IP 查询的结果。
type Info struct {
	IP        string `json:"ip"`
	Country   string `json:"country"`
	CC        string `json:"cc"`
	Region    string `json:"region"`
	City      string `json:"city"`
	Location  string `json:"location"`
	Operator  string `json:"operator"`
	ASN       string `json:"asn"`
	Kind      string `json:"kind"`
	KindLabel string `json:"kind_label"`
	Known     bool   `json:"known"`
	Error     string `json:"error,omitempty"`
}

type searcher struct {
	mu sync.Mutex // Search 会写内部 ioCount，加锁保证并发安全
	s  *xdb.Searcher
}

func (x *searcher) search(ip string) (string, error) {
	if x == nil || x.s == nil {
		return "", nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.s.Search(ip)
}

type cacheItem struct {
	info Info
	exp  time.Time
}

// Service 持有 v4/v6 内存 searcher 与带 TTL 的并发安全缓存。
type Service struct {
	v4, v6 *searcher

	mu    sync.Mutex
	cache map[string]cacheItem
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// DefaultPaths 返回 v4 / v6 xdb 默认路径：环境变量 > $CONTENT_ROOT/app_data/geo > floodctl 旧路径（存在才用）。
func DefaultPaths() (v4, v6 string) {
	root := os.Getenv("CONTENT_ROOT")
	if root == "" {
		root = "/app"
	}
	pick := func(env, name string, fallbacks ...string) string {
		if p := strings.TrimSpace(os.Getenv(env)); p != "" {
			return p
		}
		primary := filepath.Join(root, "app_data", "geo", name)
		if fileExists(primary) {
			return primary
		}
		for _, p := range fallbacks {
			if fileExists(p) {
				return p
			}
		}
		return primary
	}
	v4 = pick("IP2REGION_V4_PATH", "ip2region_v4.xdb",
		"/geo/ip2region_v4.xdb", "/root/code/was23003/waspy/config/ip2region_v4.xdb")
	v6 = pick("IP2REGION_V6_PATH", "ip2region_v6.xdb",
		"/geo/ip2region_v6.xdb", "/root/code/was23003/waspy/config/ip2region_v6.xdb")
	return v4, v6
}

func loadSearcher(ver *xdb.Version, path string) (*searcher, error) {
	buf, err := xdb.LoadContentFromFile(path)
	if err != nil {
		return nil, err
	}
	s, err := xdb.NewWithBuffer(ver, buf)
	if err != nil {
		return nil, err
	}
	return &searcher{s: s}, nil
}

// New 加载 xdb；文件缺失 / 损坏只记警告并 fail-open，永不返回 nil。路径为空用 DefaultPaths。
func New(v4Path, v6Path string) *Service {
	d4, d6 := DefaultPaths()
	if strings.TrimSpace(v4Path) == "" {
		v4Path = d4
	}
	if strings.TrimSpace(v6Path) == "" {
		v6Path = d6
	}
	svc := &Service{cache: make(map[string]cacheItem)}
	if s, err := loadSearcher(xdb.IPv4, v4Path); err != nil {
		log.Printf("geoip: 加载 v4 库失败（%s）: %v，将返回未知", v4Path, err)
	} else {
		svc.v4 = s
	}
	if s, err := loadSearcher(xdb.IPv6, v6Path); err != nil {
		log.Printf("geoip: 加载 v6 库失败（%s）: %v，IPv6 将返回未知", v6Path, err)
	} else {
		svc.v6 = s
	}
	return svc
}

// Ready 表示 v4 库已加载。
func (s *Service) Ready() bool {
	return s != nil && s.v4 != nil
}

// normalizeIP 去空白 / IPv6 zone，::ffff:v4 转 v4；非法返回 ok=false。
func normalizeIP(raw string) (string, net.IP, bool) {
	ip := strings.TrimSpace(raw)
	if i := strings.IndexByte(ip, '%'); i >= 0 {
		ip = ip[:i]
	}
	p := net.ParseIP(ip)
	if p == nil {
		return "", nil, false
	}
	if v4 := p.To4(); v4 != nil {
		return v4.String(), p, true
	}
	return p.String(), p, true
}

func cleanPart(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || s == "0" || s == "内网IP" {
		return ""
	}
	return s
}

func joinParts(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = cleanPart(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return unknown
	}
	return strings.Join(out, " · ")
}

func invalidInfo(raw string) Info {
	return Info{IP: raw, Location: unknown, Kind: NetKindUnknown, KindLabel: netKindLabel[NetKindUnknown], Error: "invalid ip"}
}

// Lookup 查询单个 IP（结果缓存）。nil 接收者安全。
func (s *Service) Lookup(ip string) Info {
	norm, parsed, ok := normalizeIP(ip)
	if !ok {
		return invalidInfo(ip)
	}
	if s == nil {
		return s.build(norm, parsed)
	}
	now := time.Now()
	s.mu.Lock()
	if it, hit := s.cache[norm]; hit && now.Before(it.exp) {
		s.mu.Unlock()
		return it.info
	}
	s.mu.Unlock()

	info := s.build(norm, parsed)

	s.mu.Lock()
	if s.cache == nil {
		s.cache = make(map[string]cacheItem)
	}
	if len(s.cache) >= cacheCap {
		s.evictLocked(now)
	}
	s.cache[norm] = cacheItem{info: info, exp: now.Add(cacheTTL)}
	s.mu.Unlock()
	return info
}

// evictLocked 先清过期项；仍超上限则随机丢弃约 1/10。
func (s *Service) evictLocked(now time.Time) {
	for k, it := range s.cache {
		if !now.Before(it.exp) {
			delete(s.cache, k)
		}
	}
	if len(s.cache) < cacheCap {
		return
	}
	drop := cacheCap / 10
	for k := range s.cache {
		delete(s.cache, k)
		if drop--; drop <= 0 {
			break
		}
	}
}

// build 实际查库并组装 Info（不经缓存）。
func (s *Service) build(norm string, parsed net.IP) Info {
	info := Info{IP: norm, Location: unknown}
	var country, prov, city, isp, cc string
	if s != nil {
		var sr *searcher
		if parsed.To4() != nil {
			sr = s.v4
		} else {
			sr = s.v6
		}
		if region, err := sr.search(norm); err == nil && region != "" {
			parts := strings.Split(region, "|")
			for len(parts) < 5 {
				parts = append(parts, "")
			}
			// Reserved（内网 / 保留段）视为未知
			if !strings.EqualFold(strings.TrimSpace(parts[0]), "Reserved") {
				country, prov, city = cleanPart(parts[0]), cleanPart(parts[1]), cleanPart(parts[2])
				isp = cleanPart(parts[3])
				cc = strings.ToUpper(cleanPart(parts[4]))
			}
		}
	}
	if isp == "" {
		isp = OrgOf(norm)
	}
	ni := ClassifyNet(isp, norm)
	info.Country, info.CC, info.Region, info.City = country, cc, prov, city
	info.Location = joinParts(country, prov, city)
	info.Operator, info.ASN, info.Kind, info.KindLabel = ni.Operator, ni.ASN, ni.Kind, ni.KindLabel
	info.Known = info.Location != unknown || info.Operator != ""
	return info
}

// LookupMany 按输入顺序批量查询，复用缓存。
func (s *Service) LookupMany(ips []string) []Info {
	out := make([]Info, len(ips))
	for i, ip := range ips {
		out[i] = s.Lookup(ip)
	}
	return out
}

// LookupSubnet 查询网段代表 IP；ISP 为空时回退 OrgOf(sample)、OrgOf(cidr)。Info.IP 为实际使用的代表 IP。
func (s *Service) LookupSubnet(cidr, sampleIP string) Info {
	sample := strings.TrimSpace(sampleIP)
	if sample == "" {
		sample = SampleIPForCIDR(cidr)
	}
	info := s.Lookup(sample)
	if info.Error != "" || info.Operator != "" {
		return info
	}
	if org := OrgOf(cidr); org != "" {
		ni := ClassifyNet(org, info.IP)
		info.Operator, info.ASN, info.Kind, info.KindLabel = ni.Operator, ni.ASN, ni.Kind, ni.KindLabel
		info.Known = true
	}
	return info
}

// Filter 按位置 / 运营商 / ASN 过滤：非空字段之间 AND，字段内多个关键字 OR。
type Filter struct{ Country, Region, City, Operator, ASN string }

// Empty 表示所有字段均无有效关键字。
func (f Filter) Empty() bool {
	return len(splitKeywords(f.Country)) == 0 && len(splitKeywords(f.Region)) == 0 &&
		len(splitKeywords(f.City)) == 0 && len(splitKeywords(f.Operator)) == 0 &&
		len(splitKeywordsWS(f.ASN)) == 0
}

// Match 判断 Info 是否满足过滤条件；Error 项在 Filter 非空时一律不匹配。
func (f Filter) Match(i Info) bool {
	if f.Empty() {
		return true
	}
	if i.Error != "" {
		return false
	}
	return matchField(f.Country, i.Country, i.CC) &&
		matchField(f.Region, i.Region) &&
		matchField(f.City, i.City) &&
		matchField(f.Operator, i.Operator) &&
		matchASN(f.ASN, i.ASN)
}

// splitKeywords 按逗号 / 分号 / 换行拆分（不按空格，避免 "United States" 被拆开）。
func splitKeywords(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case ',', '，', '、', ';', '；', '\n':
			return true
		}
		return false
	})
	out := parts[:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// splitKeywordsWS 额外按空白拆分，用于 ASN（号码不含空格）。
func splitKeywordsWS(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case ',', '，', '、', ';', '；', ' ', '\t', '\n':
			return true
		}
		return false
	})
}

func isUnknownKeyword(k string) bool {
	return k == unknown || k == "-" || strings.EqualFold(k, "unknown")
}

// matchField 关键字 OR：子串包含（不分大小写）；「未知」匹配所有候选值均为空。
func matchField(filter string, values ...string) bool {
	kws := splitKeywords(filter)
	if len(kws) == 0 {
		return true
	}
	for _, k := range kws {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if isUnknownKeyword(k) {
			empty := true
			for _, v := range values {
				if v != "" {
					empty = false
				}
			}
			if empty {
				return true
			}
			continue
		}
		lk := strings.ToLower(k)
		for _, v := range values {
			if v != "" && strings.Contains(strings.ToLower(v), lk) {
				return true
			}
		}
	}
	return false
}

// asnNumber 归一 "AS15169" / "15169" 为数字串；非纯数字返回空。
func asnNumber(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && strings.EqualFold(s[:2], "as") {
		s = s[2:]
	}
	if s == "" {
		return ""
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return strings.TrimLeft(s, "0")
}

// matchASN ASN 号完全相等（非子串）；「未知」匹配 ASN 为空。
func matchASN(filter, asn string) bool {
	kws := splitKeywordsWS(filter)
	if len(kws) == 0 {
		return true
	}
	have := asnNumber(asn)
	for _, k := range kws {
		if isUnknownKeyword(k) {
			if asn == "" {
				return true
			}
			continue
		}
		if n := asnNumber(k); n != "" && have != "" && n == have {
			return true
		}
	}
	return false
}

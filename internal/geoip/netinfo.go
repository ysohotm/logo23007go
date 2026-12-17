package geoip

import (
	"net"
	"strings"
)

// NetInfo 描述「这个 IP 归谁」：运营商 / ASN / 类型。
type NetInfo struct {
	Operator  string // 如 "Google Cloud"
	ASN       string // 如 "AS15169"，未知为空
	Kind      string // cloud | isp | unknown
	KindLabel string // 机房 / 云厂商 | 宽带 / 运营商 | 未识别
}

const (
	NetKindCloud   = "cloud"
	NetKindISP     = "isp"
	NetKindUnknown = "unknown"
)

type netRule struct {
	keys     []string // 小写子串，匹配 ip2region ISP / org 原文
	operator string
	asn      string
	kind     string
}

// netRules：先匹配先得；云 / 机房厂商为非真人流量，运营商为宽带 / 移动。
var netRules = []netRule{
	{[]string{"google"}, "Google Cloud", "AS15169", NetKindCloud},
	{[]string{"amazon", "aws"}, "Amazon AWS", "AS16509", NetKindCloud},
	{[]string{"microsoft", "azure"}, "Microsoft Azure", "AS8075", NetKindCloud},
	{[]string{"alibaba", "aliyun", "阿里"}, "阿里云", "AS37963", NetKindCloud},
	{[]string{"tencent", "腾讯"}, "腾讯云", "AS45090", NetKindCloud},
	{[]string{"huawei", "华为"}, "华为云", "AS136907", NetKindCloud},
	{[]string{"baidu", "百度"}, "百度云", "AS38365", NetKindCloud},
	{[]string{"ucloud"}, "UCloud", "AS135377", NetKindCloud},
	{[]string{"digitalocean", "digital ocean"}, "DigitalOcean", "AS14061", NetKindCloud},
	{[]string{"cloudflare"}, "Cloudflare", "AS13335", NetKindCloud},
	{[]string{"oracle"}, "Oracle Cloud", "AS31898", NetKindCloud},
	{[]string{"ovh"}, "OVH", "AS16276", NetKindCloud},
	{[]string{"hetzner"}, "Hetzner", "AS24940", NetKindCloud},
	{[]string{"linode", "akamai"}, "Akamai / Linode", "AS63949", NetKindCloud},
	{[]string{"vultr", "choopa"}, "Vultr", "AS20473", NetKindCloud},
	{[]string{"idc", "机房", "数据中心", "hosting", "datacenter", "data center", "server"}, "", "", NetKindCloud},
	{[]string{"电信", "telecom", "chinanet"}, "中国电信", "AS4134", NetKindISP},
	{[]string{"联通", "unicom"}, "中国联通", "AS4837", NetKindISP},
	{[]string{"移动", "mobile"}, "中国移动", "AS9808", NetKindISP},
	{[]string{"铁通"}, "中国铁通", "", NetKindISP},
	{[]string{"广电"}, "中国广电", "", NetKindISP},
	{[]string{"教育网", "cernet"}, "教育网", "", NetKindISP},
}

var netKindLabel = map[string]string{
	NetKindCloud:   "机房 / 云厂商",
	NetKindISP:     "宽带 / 运营商",
	NetKindUnknown: "未识别",
}

// gcpNets：ip2region 仅标 Google 的 GCP 客户网段。
// gcpNets：ip2region 仅标 Google 的 GCP 客户网段。
var gcpNets = parseNets([]string{
	"34.0.0.0/8", "35.184.0.0/13", "35.192.0.0/12", "35.208.0.0/12", "35.224.0.0/12", "35.240.0.0/13",
	"104.154.0.0/15", "104.196.0.0/14", "130.211.0.0/16", "146.148.0.0/17",
})

// ClassifyNet 把 ISP / org 原文（ip2region 或 OrgOf）归类为运营商、ASN 与粗略类型；
// 未匹配规则时保留原文。
func ClassifyNet(isp, sample string) NetInfo {
	raw := strings.TrimSpace(isp)
	low := strings.ToLower(raw)
	if low != "" {
		for _, r := range netRules {
			for _, k := range r.keys {
				if !strings.Contains(low, k) {
					continue
				}
				op := r.operator
				if op == "" {
					op = raw
				}
				return NetInfo{Operator: op, ASN: r.asn, Kind: r.kind, KindLabel: netKindLabel[r.kind]}
			}
		}
		return NetInfo{Operator: raw, Kind: NetKindUnknown, KindLabel: netKindLabel[NetKindUnknown]}
	}
	// 无 ISP 文本：GCP 网段仍可按 IP 识别
	if ip := net.ParseIP(strings.TrimSpace(sample)); ip != nil && ip.To4() != nil {
		for _, n := range gcpNets {
			if n.Contains(ip) {
				return NetInfo{Operator: "Google Cloud", ASN: "AS15169", Kind: NetKindCloud, KindLabel: netKindLabel[NetKindCloud]}
			}
		}
	}
	return NetInfo{Kind: NetKindUnknown, KindLabel: netKindLabel[NetKindUnknown]}
}

// SampleIPForCIDR 返回网段代表 IP：/32 为自身，IPv4 取网络地址+1，IPv6 取网络地址最后字节+1。
func SampleIPForCIDR(cidr string) string {
	cidr = strings.TrimSpace(cidr)
	if cidr == "" {
		return ""
	}
	if !strings.Contains(cidr, "/") {
		return cidr
	}
	ip, n, err := net.ParseCIDR(cidr)
	if err != nil {
		return ""
	}
	ones, bits := n.Mask.Size()
	if v4 := n.IP.To4(); v4 != nil && ip.To4() != nil {
		if ones >= 32 {
			return v4.String()
		}
		out := make(net.IP, 4)
		copy(out, v4)
		out[3]++
		return out.String()
	}
	v6 := n.IP.To16()
	if v6 == nil {
		return ""
	}
	if ones >= bits {
		return v6.String()
	}
	out := make(net.IP, 16)
	copy(out, v6)
	out[15]++
	return out.String()
}

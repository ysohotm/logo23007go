package geoip

import (
	"net"
	"strings"
	"sync"
)

// parseNets 解析 CIDR 列表，忽略非法项。
func parseNets(cidrs []string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			continue
		}
		out = append(out, n)
	}
	return out
}

// networkContainsNet 判断 inner 是否完全落在 outer 内。
func networkContainsNet(outer, inner *net.IPNet) bool {
	if outer == nil || inner == nil {
		return false
	}
	return outer.Contains(inner.IP) && outer.Contains(lastIP(inner))
}

func lastIP(n *net.IPNet) net.IP {
	ip := make(net.IP, len(n.IP))
	copy(ip, n.IP)
	for i := range ip {
		if i < len(n.Mask) {
			ip[i] |= ^n.Mask[i]
		}
	}
	return ip
}

func netsOverlap(a, b *net.IPNet) bool {
	if a == nil || b == nil {
		return false
	}
	return a.Contains(b.IP) || b.Contains(a.IP)
}

var orgCIDRs = []struct {
	Name  string
	CIDRs []string
}{
	{
		Name: "DigitalOcean",
		CIDRs: []string{
			"45.55.0.0/16", "64.225.0.0/16", "64.227.0.0/16", "67.205.0.0/16", "68.183.0.0/16",
			"104.131.0.0/16", "104.236.0.0/16", "104.248.0.0/16", "134.209.0.0/16", "137.184.0.0/16",
			"138.68.0.0/16", "138.197.0.0/16", "139.59.0.0/16", "141.0.0.0/16", "143.110.0.0/16",
			"143.198.0.0/16", "143.244.0.0/16", "146.190.0.0/16", "147.182.0.0/16", "157.230.0.0/16",
			"157.245.0.0/16", "159.65.0.0/16", "159.89.0.0/16", "159.203.0.0/16", "161.35.0.0/16",
			"162.243.0.0/16", "163.47.0.0/16", "164.90.0.0/16", "165.22.0.0/16", "165.227.0.0/16",
			"165.232.0.0/16", "167.71.0.0/16", "167.99.0.0/16", "167.172.0.0/16", "170.64.0.0/16",
			"174.138.0.0/16", "178.62.0.0/16", "178.128.0.0/16", "188.166.0.0/16", "192.241.0.0/16",
			"198.199.0.0/16", "198.211.0.0/16", "204.48.0.0/16", "206.81.0.0/16", "206.189.0.0/16",
			"207.154.0.0/16", "209.38.0.0/16", "209.97.0.0/16",
		},
	},
	{
		Name: "UCloud",
		CIDRs: []string{
			"103.149.0.0/16", "103.211.0.0/16", "103.218.240.0/20", "110.238.0.0/16", "152.32.0.0/16",
		},
	},
	{
		Name: "Alibaba",
		CIDRs: []string{
			"47.74.0.0/15", "47.76.0.0/14", "47.80.0.0/13", "47.88.0.0/14", "47.92.0.0/14",
			"47.96.0.0/12", "47.240.0.0/14", "47.244.0.0/15", "47.246.0.0/16", "47.250.0.0/15",
			"47.252.0.0/15", "47.254.0.0/15",
		},
	},
}

type orgEntry struct {
	name string
	nets []*net.IPNet
}

var (
	orgOnce sync.Once
	orgNets []orgEntry
)

func compileOrgNets() {
	out := make([]orgEntry, 0, len(orgCIDRs))
	for _, o := range orgCIDRs {
		nets := parseNets(o.CIDRs)
		if len(nets) == 0 {
			continue
		}
		out = append(out, orgEntry{name: o.Name, nets: nets})
	}
	orgNets = out
}

// OrgOf 在 IP / CIDR 与已知云厂商网段重叠时返回 DigitalOcean / UCloud / Alibaba。
func OrgOf(ipOrCIDR string) string {
	orgOnce.Do(compileOrgNets)
	raw := strings.TrimSpace(ipOrCIDR)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "/") {
		_, needle, err := net.ParseCIDR(raw)
		if err != nil {
			return ""
		}
		for _, e := range orgNets {
			for _, n := range e.nets {
				if networkContainsNet(n, needle) || networkContainsNet(needle, n) || netsOverlap(needle, n) {
					return e.name
				}
			}
		}
		return ""
	}
	host := raw
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return ""
	}
	for _, e := range orgNets {
		for _, n := range e.nets {
			if n.Contains(ip) {
				return e.name
			}
		}
	}
	return ""
}

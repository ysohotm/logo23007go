package geoip

import (
	"os"
	"testing"
)

func TestFilterMatch(t *testing.T) {
	g := Info{IP: "8.8.8.8", Country: "United States", CC: "US", Region: "California", Operator: "Google Cloud", ASN: "AS15169"}
	cn := Info{IP: "1.2.3.4", Country: "China", CC: "CN", Region: "Beijing", City: "Beijing", Operator: "中国电信", ASN: "AS4134"}
	unk := Info{IP: "192.168.1.1", Location: "未知"}
	bad := Info{IP: "x", Location: "未知", Error: "invalid ip"}

	cases := []struct {
		name string
		f    Filter
		i    Info
		want bool
	}{
		{"空过滤全匹配", Filter{}, g, true},
		{"空过滤含错误项", Filter{}, bad, true},
		{"逗号 OR", Filter{Country: "china,united"}, g, true},
		{"中文逗号/空格 OR", Filter{Operator: "电信，xx yy"}, cn, true},
		{"逗号 OR 全不中", Filter{Country: "japan,korea"}, g, false},
		{"不分大小写子串", Filter{Region: "CALIF"}, g, true},
		{"Country 用 CC", Filter{Country: "us"}, g, true},
		{"CC 不误中", Filter{Country: "cn"}, g, false},
		{"字段 AND", Filter{Country: "US", Operator: "Amazon"}, g, false},
		{"字段 AND 通过", Filter{Country: "US", Operator: "google"}, g, true},
		{"ASN 数字", Filter{ASN: "15169"}, g, true},
		{"ASN 带 AS 前缀", Filter{ASN: "as15169"}, g, true},
		{"ASN 非子串", Filter{ASN: "AS15"}, g, false},
		{"ASN 多个 OR", Filter{ASN: "AS1,4134"}, cn, true},
		{"未知 Country", Filter{Country: "未知"}, unk, true},
		{"未知 Country 不中已知", Filter{Country: "未知"}, g, false},
		{"未知 ASN", Filter{ASN: "-"}, unk, true},
		{"未知 ASN 不中已知", Filter{ASN: "未知"}, g, false},
		{"未知 OR 已知", Filter{Operator: "未知,google"}, g, true},
		{"Error 项不匹配", Filter{Country: "未知"}, bad, false},
		{"Error 项 ASN 不匹配", Filter{ASN: "-"}, bad, false},
	}
	for _, c := range cases {
		if got := c.f.Match(c.i); got != c.want {
			t.Errorf("%s: Match=%v want %v", c.name, got, c.want)
		}
	}
	if !(Filter{Country: " , "}).Empty() || (Filter{City: "x"}).Empty() {
		t.Error("Empty 判断错误")
	}
}

func TestClassifyNet(t *testing.T) {
	ni := ClassifyNet("Google LLC", "8.8.8.8")
	if ni.Operator != "Google Cloud" || ni.ASN != "AS15169" || ni.Kind != NetKindCloud {
		t.Errorf("Google LLC => %+v", ni)
	}
	ni = ClassifyNet("", "34.1.2.3")
	if ni.Operator != "Google Cloud" || ni.ASN != "AS15169" {
		t.Errorf("空 ISP + 34.1.2.3 => %+v", ni)
	}
	ni = ClassifyNet("Foo Net", "1.1.1.1")
	if ni.Operator != "Foo Net" || ni.Kind != NetKindUnknown {
		t.Errorf("未匹配应保留原文: %+v", ni)
	}
	if ni = ClassifyNet("", "1.1.1.1"); ni.Operator != "" || ni.KindLabel != "未识别" {
		t.Errorf("全空 => %+v", ni)
	}
}

func TestLookupInvalid(t *testing.T) {
	svc := New("/nonexistent/v4.xdb", "/nonexistent/v6.xdb")
	if svc == nil || svc.Ready() {
		t.Fatal("缺文件应返回非 nil 且 Ready=false")
	}
	for _, s := range []*Service{svc, nil} {
		i := s.Lookup("not-an-ip")
		if i.Error != "invalid ip" || i.IP != "not-an-ip" || i.Location != "未知" || i.Known {
			t.Errorf("非法 IP => %+v", i)
		}
		// fail-open
		if i := s.Lookup("8.8.8.8"); i.Location != "未知" || i.Error != "" {
			t.Errorf("fail-open => %+v", i)
		}
	}
	if i := svc.Lookup(" ::ffff:34.1.2.3%eth0 "); i.IP != "34.1.2.3" || i.Operator != "Google Cloud" {
		t.Errorf("规范化 => %+v", i)
	}
	if got := svc.LookupMany([]string{"x", "34.1.2.3"}); len(got) != 2 || got[0].Error == "" || got[1].ASN != "AS15169" {
		t.Errorf("LookupMany => %+v", got)
	}
}

func TestSampleIPForCIDR(t *testing.T) {
	cases := map[string]string{
		"1.2.3.0/24":    "1.2.3.1",
		"1.2.3.4/32":    "1.2.3.4",
		"1.2.3.4":       "1.2.3.4",
		"2001:db8::/48": "2001:db8::1",
		"":              "",
		"bad/24":        "",
	}
	for in, want := range cases {
		if got := SampleIPForCIDR(in); got != want {
			t.Errorf("SampleIPForCIDR(%q)=%q want %q", in, got, want)
		}
	}
}

func TestLookupSubnetOrgFallback(t *testing.T) {
	svc := New("/nonexistent/v4.xdb", "/nonexistent/v6.xdb")
	i := svc.LookupSubnet("45.55.0.0/16", "")
	if i.IP != "45.55.0.1" || i.Operator != "DigitalOcean" || i.ASN != "AS14061" {
		t.Errorf("LookupSubnet => %+v", i)
	}
}

func TestIntegration(t *testing.T) {
	v4 := os.Getenv("IP2REGION_V4_PATH")
	if v4 == "" {
		v4 = "/root/code/was23003/waspy/config/ip2region_v4.xdb"
	}
	if _, err := os.Stat(v4); err != nil {
		t.Skipf("xdb 不存在: %s", v4)
	}
	v6 := os.Getenv("IP2REGION_V6_PATH")
	if v6 == "" {
		v6 = "/root/code/was23003/waspy/config/ip2region_v6.xdb"
	}
	svc := New(v4, v6)
	if !svc.Ready() {
		t.Fatal("v4 应已加载")
	}
	i := svc.Lookup("8.8.8.8")
	if i.Country != "United States" || i.Region != "California" || i.Operator != "Google Cloud" || i.ASN != "AS15169" || i.CC != "US" || !i.Known {
		t.Errorf("8.8.8.8 => %+v", i)
	}
	if p := svc.Lookup("192.168.1.1"); p.Location != "未知" {
		t.Errorf("192.168.1.1 => %+v", p)
	}
	if again := svc.Lookup("8.8.8.8"); again != i {
		t.Errorf("缓存结果不一致")
	}
	if _, err := os.Stat(v6); err == nil {
		t.Logf("v6 2001:4860:4860::8888 => %+v", svc.Lookup("2001:4860:4860::8888"))
	}
}

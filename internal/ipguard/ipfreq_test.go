package ipguard

import (
	"fmt"
	"testing"
	"time"
)

// freqBase 对齐到 10 秒桶起点。
var freqBase = time.Unix(1_800_000_000, 0)

func freqFind(t *testing.T, rows []IPFreq, ip string) IPFreq {
	t.Helper()
	for _, r := range rows {
		if r.IP == ip {
			return r
		}
	}
	t.Fatalf("ip %s not found in %+v", ip, rows)
	return IPFreq{}
}

func TestFreqAcrossBuckets(t *testing.T) {
	if freqBase.Unix()%freqBucketSec != 0 {
		t.Fatal("freqBase not aligned")
	}
	f := NewFreqTracker()
	now := freqBase.Add(5 * time.Second) // 当前桶起点 = freqBase
	// 当前桶
	f.Record(now, "1.2.3.4", "CN", OutcomeAllowed)
	f.Record(now, "1.2.3.4", "", ReasonRateLimit)
	// 50 秒前的桶：仍在 1m
	f.Record(freqBase.Add(-50*time.Second), "1.2.3.4", "US", ReasonDenied)
	// 60 秒前的桶：只在 5m
	f.Record(freqBase.Add(-60*time.Second), "1.2.3.4", "", ReasonRateLimit)
	f.Record(freqBase.Add(-60*time.Second), "1.2.3.4", "", ReasonBlacklist)
	// 290 秒前：仍在 5m
	f.Record(freqBase.Add(-290*time.Second), "1.2.3.4", "", OutcomeAllowed)
	// 310 秒前：超出 5m，应排除
	f.Record(freqBase.Add(-310*time.Second), "9.9.9.9", "", OutcomeAllowed)
	// 未来桶不计
	f.Record(freqBase.Add(20*time.Second), "8.8.8.8", "", OutcomeAllowed)
	f.Record(freqBase.Add(-5*time.Second), "", "", OutcomeAllowed) // 空 IP 忽略

	rows, total := f.Top(now, 0)
	if total != 1 || len(rows) != 1 {
		t.Fatalf("total=%d rows=%+v", total, rows)
	}
	r := freqFind(t, rows, "1.2.3.4")
	if r.Last1m != 3 || r.Last5m != 6 {
		t.Fatalf("last1m=%d last5m=%d", r.Last1m, r.Last5m)
	}
	if r.Rej1m != 1 || r.Rej5m != 2 || r.Blocked5m != 2 {
		t.Fatalf("rej1m=%d rej5m=%d blk=%d", r.Rej1m, r.Rej5m, r.Blocked5m)
	}
	if r.Country != "CN" {
		t.Fatalf("country=%q want latest CN", r.Country)
	}
	if r.Subnet != "1.2.3.0/24" {
		t.Fatalf("subnet=%q", r.Subnet)
	}
	if r.RejTotal != 0 || !r.LastRej.IsZero() || r.Window != 0 || r.SubnetWindow != 0 {
		t.Fatalf("guard-filled fields should be zero: %+v", r)
	}
}

func TestFreqOldBucketsExcluded(t *testing.T) {
	f := NewFreqTracker()
	f.Record(freqBase, "1.2.3.4", "", OutcomeAllowed)
	rows, total := f.Top(freqBase.Add(5*time.Minute), 0)
	if total != 0 || len(rows) != 0 {
		t.Fatalf("want empty after 5m, got %d %+v", total, rows)
	}
	rows, _ = f.Top(freqBase.Add(5*time.Minute-time.Second), 0)
	if len(rows) != 1 || rows[0].Last5m != 1 || rows[0].Last1m != 0 {
		t.Fatalf("want in 5m only, got %+v", rows)
	}
}

func TestFreqBucketWrapResets(t *testing.T) {
	f := NewFreqTracker()
	for i := 0; i < 5; i++ {
		f.Record(freqBase, "1.2.3.4", "", ReasonRateLimit)
	}
	later := freqBase.Add(freqBuckets * freqBucketSec * time.Second) // 同一槽位
	f.Record(later, "1.2.3.4", "", OutcomeAllowed)
	rows, total := f.Top(later, 0)
	if total != 1 || rows[0].Last5m != 1 || rows[0].Rej5m != 0 {
		t.Fatalf("bucket not reset: %+v", rows)
	}
}

func TestFreqTopOrderLimit(t *testing.T) {
	f := NewFreqTracker()
	rec := func(ip string, n int) {
		for i := 0; i < n; i++ {
			f.Record(freqBase, ip, "", OutcomeAllowed)
		}
	}
	rec("10.0.0.3", 2)
	rec("10.0.0.1", 5)
	rec("10.0.0.2", 2)
	rec("2001:db8::1", 1)
	rows, total := f.Top(freqBase, 3)
	if total != 4 || len(rows) != 3 {
		t.Fatalf("total=%d len=%d", total, len(rows))
	}
	want := []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}
	for i, ip := range want {
		if rows[i].IP != ip {
			t.Fatalf("order %d: got %s want %s (%+v)", i, rows[i].IP, ip, rows)
		}
	}
	all, _ := f.Top(freqBase, 0)
	if len(all) != 4 || freqFind(t, all, "2001:db8::1").Subnet != "2001:db8::/48" {
		t.Fatalf("all=%+v", all)
	}
}

func TestFreqReset(t *testing.T) {
	f := NewFreqTracker()
	f.Record(freqBase, "1.2.3.4", "", OutcomeAllowed)
	f.Reset()
	if rows, total := f.Top(freqBase, 0); total != 0 || len(rows) != 0 {
		t.Fatalf("not reset: %+v", rows)
	}
	f.Record(freqBase, "1.2.3.4", "", OutcomeAllowed)
	if _, total := f.Top(freqBase, 0); total != 1 {
		t.Fatalf("record after reset failed")
	}
}

func TestFreqMaxKeys(t *testing.T) {
	f := NewFreqTracker()
	for i := 0; i < freqMaxKeysPerBucket+10; i++ {
		f.Record(freqBase, fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255), "", OutcomeAllowed)
	}
	if _, total := f.Top(freqBase, 1); total != freqMaxKeysPerBucket {
		t.Fatalf("total=%d", total)
	}
}

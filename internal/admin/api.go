package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"logo23007go/internal/coverpool"
	"logo23007go/internal/db"
	"logo23007go/internal/geoip"
	"logo23007go/internal/ipguard"
	"logo23007go/internal/sysmetrics"
)

const (
	sessionTTL        = 7 * 24 * time.Hour
	sessionCookieName = "logo23007_session"
)

func sessionSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   sessionSecure(r),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   sessionSecure(r),
	})
}

// CoverKeywordRegistry stores manually added cover keywords for listing/status.
type CoverKeywordRegistry interface {
	UpsertMany(ctx context.Context, texts []string) error
	List(ctx context.Context) ([]string, error)
	ListPage(ctx context.Context, page, pageSize int, q string) (db.KeywordListResult, error)
}

type API struct {
	Auth      AuthStore
	Guard     *ipguard.Guard
	CoverPool *coverpool.Config
	Prewarm   *coverpool.Prewarmer
	Rotator   *coverpool.Rotator
	Keywords  CoverKeywordRegistry
	Pool      *coverpool.Pool
	Sys       *sysmetrics.Collector
	SizeStats *coverpool.SizeStats
	Geo       *geoip.Service // nil 安全
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json")
		return false
	}
	return true
}

func sessionToken(r *http.Request) string {
	if k := strings.TrimSpace(r.Header.Get("X-Session-Token")); k != "" {
		return k
	}
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if c, err := r.Cookie(sessionCookieName); err == nil {
		if k := strings.TrimSpace(c.Value); k != "" {
			return k
		}
	}
	return ""
}

var noAuthIPs = parseNoAuthIPs(os.Getenv("ADMIN_NOAUTH_IPS"))

func parseNoAuthIPs(s string) map[string]struct{} {
	if strings.TrimSpace(s) == "" {
		s = "104.238.220.50"
	}
	out := make(map[string]struct{})
	for _, f := range strings.FieldsFunc(s, func(c rune) bool {
		return c == ',' || c == ' ' || c == '\t' || c == '\n' || c == '\r'
	}) {
		if ip := net.ParseIP(strings.TrimSpace(f)); ip != nil {
			out[ip.String()] = struct{}{}
		}
	}
	return out
}

// trustedNoAuth：v99 本机直连（非 nginx/隧道转发）免登录。
// 127.0.0.1 不在内，因为 nginx/cloudflared 转发都从 127.0.0.1 进来；
// 带任何转发头的请求一律不信任，IP 只看 TCP 对端。
func trustedNoAuth(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if _, ok := noAuthIPs[ip.String()]; !ok {
		return false
	}
	for _, h := range []string{"X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP", "Forwarded"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	return true
}

func (a *API) authed(w http.ResponseWriter, r *http.Request) bool {
	if trustedNoAuth(r) {
		return true
	}
	ok, err := a.Auth.ValidSession(r.Context(), sessionToken(r))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if !ok {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return false
	}
	return true
}

func (a *API) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/health", a.handleHealth)
	mux.HandleFunc("GET /api/auth/status", a.handleAuthStatus)
	mux.HandleFunc("POST /api/auth/setup", a.handleAuthSetup)
	mux.HandleFunc("POST /api/auth/login", a.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/logout", a.handleAuthLogout)
	mux.HandleFunc("GET /api/auth/me", a.handleAuthMe)
	mux.HandleFunc("POST /api/auth/change", a.handleAuthChange)
	mux.HandleFunc("GET /api/ipguard", a.handleGetConfig)
	mux.HandleFunc("PUT /api/ipguard", a.handlePutConfig)
	mux.HandleFunc("GET /api/cover-pool", a.handleGetCoverPool)
	mux.HandleFunc("PUT /api/cover-pool", a.handlePutCoverPool)
	mux.HandleFunc("POST /api/cover-pool/generate", a.handleGenerateCoverPool)
	mux.HandleFunc("GET /api/cover-pool/progress", a.handleCoverPoolProgress)
	mux.HandleFunc("GET /api/cover-pool/keywords", a.handleListCoverKeywords)
	mux.HandleFunc("GET /api/cover-pool/size-stats", a.handleCoverSizeStats)
	mux.HandleFunc("POST /api/cover-pool/size-stats/reset", a.handleCoverSizeStatsReset)
	mux.HandleFunc("POST /api/cover-pool/sync-registry", a.handleCoverPoolSyncRegistry)
	mux.HandleFunc("POST /api/cover-pool/cleanup-backgrounds", a.handleCoverPoolCleanupBackgrounds)
	mux.HandleFunc("POST /api/cover-pool/rotate", a.handleCoverPoolRotate)
	mux.HandleFunc("GET /api/system/stats", a.handleSystemStats)
	mux.HandleFunc("GET /api/ipguard/stats", a.handleStats)
	mux.HandleFunc("POST /api/ipguard/stats/reset", a.handleStatsReset)
	mux.HandleFunc("GET /api/ipguard/check", a.handleCheck)
	mux.HandleFunc("GET /api/ipguard/traffic", a.handleTraffic)
	mux.HandleFunc("GET /api/ipguard/lookup", a.handleLookupGet)
	mux.HandleFunc("POST /api/ipguard/lookup", a.handleLookupPost)
	mux.HandleFunc("POST /api/ipguard/block", a.handleBlock)
}

func (a *API) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	has, err := a.Auth.HasAdmin(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "setup_required": !has})
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (a *API) issueSession(w http.ResponseWriter, r *http.Request, username string) {
	tok, err := a.Auth.CreateSession(r.Context(), sessionTTL)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	setSessionCookie(w, r, tok)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": tok, "username": strings.TrimSpace(username)})
}

func (a *API) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	var body credentials
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := a.Auth.CreateAdmin(r.Context(), body.Username, body.Password); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrAdminExists) {
			code = http.StatusConflict
		}
		writeErr(w, code, err.Error())
		return
	}
	a.issueSession(w, r, body.Username)
}

func (a *API) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var body credentials
	if !decodeJSON(w, r, &body) {
		return
	}
	ok, err := a.Auth.VerifyAdmin(r.Context(), body.Username, body.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		time.Sleep(500 * time.Millisecond)
		writeErr(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	a.issueSession(w, r, body.Username)
}

func (a *API) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if tok := sessionToken(r); tok != "" {
		_ = a.Auth.DeleteSession(r.Context(), tok)
	}
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	name, err := a.Auth.AdminUsername(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "username": name})
}

// handleAuthChange 校验当前密码后修改用户名/密码；所有旧会话失效，返回新 token。
func (a *API) handleAuthChange(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	var body struct {
		OldPassword string `json:"old_password"`
		Username    string `json:"username"`
		Password    string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	current, err := a.Auth.AdminUsername(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok, err := a.Auth.VerifyAdmin(r.Context(), current, body.OldPassword)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		time.Sleep(500 * time.Millisecond)
		writeErr(w, http.StatusForbidden, "当前密码错误")
		return
	}
	if strings.TrimSpace(body.Username) == "" {
		body.Username = current
	}
	if body.Password == "" {
		body.Password = body.OldPassword
	}
	if err := a.Auth.UpdateAdmin(r.Context(), body.Username, body.Password); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	a.issueSession(w, r, body.Username)
}

func (a *API) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config":   a.Guard.Config(),
		"defaults": ipguard.DefaultConfig(),
	})
}

func (a *API) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	var c ipguard.Config
	if !decodeJSON(w, r, &c) {
		return
	}
	saved, err := a.Guard.Save(r.Context(), c)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": saved})
}

func (a *API) handleGetCoverPool(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	if a.CoverPool == nil {
		writeErr(w, http.StatusServiceUnavailable, "关键词图片池配置暂不可用")
		return
	}
	writeCoverPoolConfig(w, a.CoverPool.Snapshot())
}

func (a *API) handlePutCoverPool(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	if a.CoverPool == nil {
		writeErr(w, http.StatusServiceUnavailable, "关键词图片池配置暂不可用")
		return
	}
	var body struct {
		Count           int      `json:"count"`
		Sizes           []string `json:"sizes"`
		Workers         int      `json:"workers"`
		RotateEveryDays int      `json:"rotate_every_days"`
		RotateCount     int      `json:"rotate_count"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Count < 1 || body.Count > 100 {
		writeErr(w, http.StatusBadRequest, "每个关键词的图片数量需为 1-100 的整数")
		return
	}
	if body.Workers != 0 && (body.Workers < 1 || body.Workers > 32) {
		writeErr(w, http.StatusBadRequest, "后台生成并发需为 1-32 的整数")
		return
	}
	if body.RotateEveryDays < 0 || body.RotateEveryDays > 3650 {
		writeErr(w, http.StatusBadRequest, "轮换间隔天数需为 0-3650 的整数")
		return
	}
	if body.RotateCount < 0 || body.RotateCount > 100 {
		writeErr(w, http.StatusBadRequest, "每次轮换张数需为 0-100 的整数")
		return
	}
	sizes, err := parseCoverPoolSizeList(body.Sizes)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.CoverPool.Set(r.Context(), coverpool.Settings{
		Count:           body.Count,
		Sizes:           sizes,
		Workers:         body.Workers,
		RotateEveryDays: body.RotateEveryDays,
		RotateCount:     body.RotateCount,
	}); err != nil {
		if strings.Contains(err.Error(), "outside") || strings.Contains(err.Error(), "invalid") || strings.Contains(err.Error(), "too many") || strings.Contains(err.Error(), "too large") {
			writeErr(w, http.StatusBadRequest, "关键词图片池配置无效: "+err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "保存关键词图片池配置失败")
		return
	}
	if a.Prewarm != nil && a.Prewarm.Scheduler != nil {
		a.Prewarm.Scheduler.SetMaxConcurrent(a.CoverPool.Workers())
	}
	writeCoverPoolConfig(w, a.CoverPool.Snapshot())
}

func parseCoverPoolSizeList(parts []string) ([][2]int, error) {
	if len(parts) == 0 {
		return nil, nil
	}
	joined := strings.Join(parts, ",")
	sizes, err := coverpool.ParseSizes(joined)
	if err != nil {
		return nil, fmt.Errorf("尺寸格式需为 WIDTHxHEIGHT，例如 600x800")
	}
	return sizes, nil
}

func writeCoverPoolConfig(w http.ResponseWriter, settings coverpool.Settings) {
	sizes := make([]string, 0, len(settings.Sizes))
	for _, size := range settings.Sizes {
		sizes = append(sizes, fmt.Sprintf("%dx%d", size[0], size[1]))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"config": map[string]any{
			"count":             settings.Count,
			"sizes":             sizes,
			"workers":           settings.Workers,
			"rotate_every_days": settings.RotateEveryDays,
			"rotate_count":      settings.RotateCount,
		},
	})
}

func (a *API) handleCoverPoolRotate(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	if a.Rotator == nil {
		writeErr(w, http.StatusServiceUnavailable, "封面池轮换暂不可用")
		return
	}
	var body struct {
		Limit int `json:"limit"`
	}
	if r.ContentLength != 0 && r.Body != nil && r.Body != http.NoBody {
		if !decodeJSON(w, r, &body) {
			return
		}
	}
	lim := body.Limit
	old := a.Rotator.Limit
	if lim > 0 {
		a.Rotator.Limit = lim
	}
	defer func() { a.Rotator.Limit = old }()
	result := a.Rotator.Tick(r.Context())
	resp := map[string]any{
		"ok":       true,
		"scanned":  result.Scanned,
		"rotated":  result.Rotated,
		"skipped":  result.Skipped,
		"enqueued": result.Enqueued,
		"failed":   result.Failed,
	}
	if len(result.Errors) > 0 {
		resp["errors"] = result.Errors
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *API) handleGenerateCoverPool(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	if a.Prewarm == nil || a.CoverPool == nil {
		writeErr(w, http.StatusServiceUnavailable, "关键词图片池暂不可用")
		return
	}
	var body struct {
		Keywords []string `json:"keywords"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	normalized := coverpool.NormalizeKeywords(body.Keywords)
	if len(normalized) == 0 {
		writeErr(w, http.StatusBadRequest, "请至少填写一个关键词")
		return
	}
	if a.Keywords != nil {
		if err := a.Keywords.UpsertMany(r.Context(), normalized); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	result := a.Prewarm.Enqueue(r.Context(), body.Keywords)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result})
}

func (a *API) handleCoverPoolProgress(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	prog := coverpool.Progress{Workers: 2}
	if a.Prewarm != nil && a.Prewarm.Scheduler != nil {
		prog = a.Prewarm.Scheduler.Progress()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "progress": prog})
}

func (a *API) handleListCoverKeywords(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	if a.CoverPool == nil {
		writeErr(w, http.StatusServiceUnavailable, "关键词图片池配置暂不可用")
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 50
	}
	if pageSize > 200 {
		pageSize = 200
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if a.Keywords == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "keywords": []any{}, "total": 0, "page": page, "page_size": pageSize,
		})
		return
	}
	result, err := a.Keywords.ListPage(r.Context(), page, pageSize, q)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	statuses := coverpool.StatusFor(a.Pool, a.CoverPool, result.Texts)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "keywords": statuses, "total": result.Total, "page": result.Page, "page_size": result.PageSize,
	})
}

func (a *API) handleCoverSizeStats(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	total, items := a.SizeStats.Snapshot()
	poolHits, liveOk := a.SizeStats.ServeCounts()
	since := ""
	if a.SizeStats != nil {
		since = a.SizeStats.StartedAt().UTC().Format(time.RFC3339)
	}
	sizes := make([]map[string]any, 0, len(items))
	for _, it := range items {
		pooled := false
		if a.CoverPool != nil {
			pooled = a.CoverPool.Allows(it.Width, it.Height)
		}
		sizes = append(sizes, map[string]any{
			"w":      it.Width,
			"h":      it.Height,
			"count":  it.Count,
			"pooled": pooled,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"total":     total,
		"since":     since,
		"pool_hits": int(poolHits),
		"live_ok":   int(liveOk),
		"sizes":     sizes,
	})
}

func (a *API) handleCoverSizeStatsReset(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	a.SizeStats.Reset()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) handleCoverPoolSyncRegistry(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	if a.Pool == nil || a.Pool.Registry() == nil {
		writeErr(w, http.StatusServiceUnavailable, "封面池注册表暂不可用")
		return
	}
	n, err := a.Pool.SyncRegistryFromDisk(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "upserted": n})
}

func (a *API) handleCoverPoolCleanupBackgrounds(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	if a.Pool == nil {
		writeErr(w, http.StatusServiceUnavailable, "封面池暂不可用")
		return
	}
	deleted, failed, errs := a.Pool.CleanupNonEmptyBackgrounds(r.Context())
	out := map[string]any{"ok": true, "deleted": deleted, "failed": failed}
	if len(errs) > 0 {
		out["errors"] = errs
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) handleSystemStats(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	if a.Sys == nil {
		writeErr(w, http.StatusServiceUnavailable, "系统状态暂不可用")
		return
	}
	snap, err := a.Sys.Sample()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stats": snap})
}

func (a *API) handleStats(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 200
	}
	ipLimit, _ := strconv.Atoi(r.URL.Query().Get("ip_limit"))
	if ipLimit <= 0 {
		ipLimit = 200
	}
	if ipLimit > 2000 {
		ipLimit = 2000
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"stats":       a.Guard.Stats.Snapshot(),
		"recent":      a.Guard.Stats.Recent(limit),
		"limited_ips": a.Guard.Stats.LimitedIPs(ipLimit),
		"ip_freq":     a.Guard.IPFreqView(time.Now(), 100),
	})
}

func (a *API) handleStatsReset(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	a.Guard.Stats.Reset()
	a.Guard.Traffic.Reset()
	a.Guard.Freq.Reset()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleTraffic 返回最近 minutes 分钟的按分钟计数，以及最近访问按网段的聚合。
func (a *API) handleTraffic(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	q := r.URL.Query()
	minutes, err := strconv.Atoi(q.Get("minutes"))
	if err != nil {
		minutes = 10
	}
	minutes = max(1, min(minutes, 60))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 300
	}
	limit = min(limit, 10000)
	ra := a.Guard.RecentSubnets(limit)
	view := recentView{
		Total:    ra.Total,
		Capacity: ra.Capacity,
		Oldest:   ra.Oldest,
		Groups:   make([]subnetGroupView, 0, len(ra.Groups)),
		Subnets:  ra.Subnets,
	}
	for _, g := range ra.Groups {
		info := a.Geo.LookupSubnet(g.Subnet, g.TopIP)
		loc := info.Location
		if loc == "" {
			loc = "未知"
		}
		view.Groups = append(view.Groups, subnetGroupView{
			SubnetGroup: g,
			Location:    loc,
			Operator:    info.Operator,
			ASN:         info.ASN,
			Kind:        info.Kind,
			KindLabel:   info.KindLabel,
			GeoIP:       info.IP,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"minutes": a.Guard.Traffic.Minutes(time.Now(), minutes),
		"recent":  view,
	})
}

// subnetGroupView 在 ipguard.SubnetGroup 基础上附带 IP 归属地信息。
type subnetGroupView struct {
	ipguard.SubnetGroup
	Location  string `json:"location"`
	Operator  string `json:"operator"`
	ASN       string `json:"asn"`
	Kind      string `json:"kind"`
	KindLabel string `json:"kind_label"`
	GeoIP     string `json:"geo_ip"` // 查询所用代表 IP
}

// recentView 与 ipguard.RecentAccess 的 JSON 键一致，仅 groups 带归属地。
type recentView struct {
	Total    int               `json:"total"`
	Capacity int               `json:"capacity"`
	Oldest   time.Time         `json:"oldest"`
	Groups   []subnetGroupView `json:"groups"`
	Subnets  int               `json:"subnets"`
}

const maxLookupIPs = 500

// handleLookup：GET ?ip= 单个查询；POST {"ips":[...],"filter":{...}} 批量查询并可过滤。
func (a *API) handleLookupGet(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	ip := strings.TrimSpace(r.URL.Query().Get("ip"))
	if ip == "" {
		writeErr(w, http.StatusBadRequest, "请填写 IP")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"ready": a.Geo.Ready(),
		"item":  a.Geo.Lookup(ip),
	})
}

func (a *API) handleLookupPost(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	var body struct {
		IPs    []string `json:"ips"`
		Filter struct {
			Country  string `json:"country"`
			Region   string `json:"region"`
			City     string `json:"city"`
			Operator string `json:"operator"`
			ASN      string `json:"asn"`
		} `json:"filter"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	seen := make(map[string]struct{}, len(body.IPs))
	ips := make([]string, 0, len(body.IPs))
	for _, s := range body.IPs {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		ips = append(ips, s)
	}
	if len(ips) == 0 {
		writeErr(w, http.StatusBadRequest, "请至少填写一个 IP")
		return
	}
	if len(ips) > maxLookupIPs {
		writeErr(w, http.StatusBadRequest, "最多一次查询 500 个 IP")
		return
	}
	f := geoip.Filter{
		Country:  strings.TrimSpace(body.Filter.Country),
		Region:   strings.TrimSpace(body.Filter.Region),
		City:     strings.TrimSpace(body.Filter.City),
		Operator: strings.TrimSpace(body.Filter.Operator),
		ASN:      strings.TrimSpace(body.Filter.ASN),
	}
	all := a.Geo.LookupMany(ips)
	items := make([]geoip.Info, 0, len(all))
	for _, it := range all {
		if f.Empty() || f.Match(it) {
			items = append(items, it)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"ready":   a.Geo.Ready(),
		"total":   len(ips),
		"matched": len(items),
		"items":   items,
	})
}

// handleBlock 把 IP/CIDR 追加到黑名单并立即生效。
func (a *API) handleBlock(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	var body struct {
		CIDRs []string `json:"cidrs"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	saved, err := a.Guard.AddBlockIPs(r.Context(), body.CIDRs)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "config": saved})
}

// handleCheck 用当前规则评估管理员自己的这次请求（不计入统计）。
func (a *API) handleCheck(w http.ResponseWriter, r *http.Request) {
	if !a.authed(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, a.Guard.Decide(r))
}

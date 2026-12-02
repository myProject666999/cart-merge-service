package cartmerge

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// ---------- 内存测试替身 ----------

type fakeCatalog struct {
	mu       sync.Mutex
	products map[string]Product
	fail     map[string]bool
}

func newFakeCatalog() *fakeCatalog {
	return &fakeCatalog{
		products: make(map[string]Product),
		fail:     make(map[string]bool),
	}
}

func (c *fakeCatalog) Lookup(sku string) (Product, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail[sku] {
		return Product{}, false, errors.New("catalog boom: " + sku)
	}
	p, ok := c.products[sku]
	return p, ok, nil
}

func (c *fakeCatalog) set(sku string, p Product) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.products[sku] = p
}

func (c *fakeCatalog) setPrice(sku string, price int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.products[sku]
	p.Price = price
	c.products[sku] = p
}

func (c *fakeCatalog) failOn(sku string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fail[sku] = true
}

func (c *fakeCatalog) heal(sku string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.fail, sku)
}

type fakeHistory struct {
	mu    sync.Mutex
	count map[string]int
	fail  map[string]bool
}

func newFakeHistory() *fakeHistory {
	return &fakeHistory{count: make(map[string]int), fail: make(map[string]bool)}
}

func (h *fakeHistory) Purchased(user, sku string) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.fail[sku] {
		return 0, errors.New("history boom: " + sku)
	}
	return h.count[user+"|"+sku], nil
}

func (h *fakeHistory) setPurchased(user, sku string, n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.count[user+"|"+sku] = n
}

func (h *fakeHistory) failOn(sku string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fail[sku] = true
}

func (h *fakeHistory) heal(sku string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.fail, sku)
}

type fakeClock struct {
	mu sync.Mutex
	t  int64
}

func (c *fakeClock) now() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) set(t int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// ---------- 请求辅助 ----------

func send(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, rdr)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s: %v\nbody: %s", rec.Body.String(), err, rec.Body.String())
	}
	return out
}

// priceSetter 是测试替身共同实现的价格调整接口。
type priceSetter interface {
	setPrice(sku string, price int)
}

// seedLine 通过加入商品接口造一行带指定快照价与快照时间的购物车行。
func seedLine(t *testing.T, h http.Handler, cat Catalog, clock *fakeClock,
	path, sku string, qty int, price int, takenAt int64,
) {
	t.Helper()
	cat.(priceSetter).setPrice(sku, price)
	clock.set(takenAt)
	rec := send(t, h, http.MethodPost, path, itemRequest{SKU: sku, Qty: qty})
	if rec.Code != http.StatusOK {
		t.Fatalf("seed %s %s: status %d body %s", path, sku, rec.Code, rec.Body.String())
	}
}

// exampleCatalog 构造数值例子所需的目录（合并时点的最终状态）。
func exampleCatalog() *fakeCatalog {
	cat := newFakeCatalog()
	cat.set("A", Product{Price: 2600, Limit: 5, OnShelf: true})
	cat.set("B", Product{Price: 900, Limit: 0, OnShelf: true})
	cat.set("C", Product{Price: 100, Limit: 0, OnShelf: false})
	cat.set("D", Product{Price: 15000, Limit: 1, OnShelf: true})
	cat.set("E", Product{Price: 500, Limit: 10, OnShelf: true})
	cat.set("F", Product{Price: 750, Limit: 0, OnShelf: true})
	cat.set("G", Product{Price: 300, Limit: 0, OnShelf: true})
	return cat
}

// seedExampleCarts 造好数值例子中的登录车与匿名车。
func seedExampleCarts(t *testing.T, h http.Handler, cat *fakeCatalog, clock *fakeClock) {
	t.Helper()
	userPath := "/users/u1/items"
	anonPath := "/anonymous/an1/items"
	// 登录车
	seedLine(t, h, cat, clock, userPath, "A", 2, 2500, 1500000)
	seedLine(t, h, cat, clock, userPath, "B", 1, 800, 1000000)
	seedLine(t, h, cat, clock, userPath, "D", 1, 15000, 1900000)
	// 匿名车（注意 A、B 的加入顺序与规格一致）
	seedLine(t, h, cat, clock, anonPath, "A", 4, 2400, 1600000)
	seedLine(t, h, cat, clock, anonPath, "C", 1, 100, 1600000)
	seedLine(t, h, cat, clock, anonPath, "E", 3, 500, 1990000)
	seedLine(t, h, cat, clock, anonPath, "B", 2, 800, 1100000)
	seedLine(t, h, cat, clock, anonPath, "F", 1, 700, 1395200)
	seedLine(t, h, cat, clock, anonPath, "G", 1, 280, 1395201)
	// 恢复目录最终价并把时钟拨到合并时点
	cat.set("A", Product{Price: 2600, Limit: 5, OnShelf: true})
	cat.set("B", Product{Price: 900, Limit: 0, OnShelf: true})
	cat.set("D", Product{Price: 15000, Limit: 1, OnShelf: true})
	cat.set("E", Product{Price: 500, Limit: 10, OnShelf: true})
	cat.set("F", Product{Price: 750, Limit: 0, OnShelf: true})
	cat.set("G", Product{Price: 300, Limit: 0, OnShelf: true})
	clock.set(2000000)
}

func newExampleHandler(t *testing.T, maxLines int) (http.Handler, *fakeCatalog, *fakeHistory, *fakeClock) {
	t.Helper()
	cat := exampleCatalog()
	hist := newFakeHistory()
	hist.setPurchased("u1", "A", 1)
	hist.setPurchased("u1", "D", 1)
	clock := &fakeClock{}
	svc := NewService(cat, hist, clock.now, WithMaxLines(maxLines))
	h := NewHandler(svc)
	seedExampleCarts(t, h, cat, clock)
	return h, cat, hist, clock
}

// ---------- 测试 ----------

func TestMergeNumericalExample(t *testing.T) {
	h, _, _, _ := newExampleHandler(t, 20)

	rec := send(t, h, http.MethodPost, "/users/u1/merge", mergeRequest{Cart: "an1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("merge status = %d, body %s", rec.Code, rec.Body.String())
	}
	resp := decodeBody[MergeResponse](t, rec)

	wantItems := []Line{
		{SKU: "A", Qty: 4, Price: 2400, TakenAt: 1600000},
		{SKU: "B", Qty: 3, Price: 900, TakenAt: 2000000},
		{SKU: "E", Qty: 3, Price: 500, TakenAt: 1990000},
		{SKU: "F", Qty: 1, Price: 750, TakenAt: 2000000},
		{SKU: "G", Qty: 1, Price: 280, TakenAt: 1395201},
	}
	assertLines(t, "items", resp.Items, wantItems)

	wantRemoved := []RemovedLine{
		{Line: Line{SKU: "D", Qty: 1, Price: 15000, TakenAt: 1900000}, Reason: "limit_exhausted"},
		{Line: Line{SKU: "C", Qty: 1, Price: 100, TakenAt: 1600000}, Reason: "off_shelf"},
	}
	if len(resp.Removed) != len(wantRemoved) {
		t.Fatalf("removed len = %d, want %d (%+v)", len(resp.Removed), len(wantRemoved), resp.Removed)
	}
	for i, want := range wantRemoved {
		if resp.Removed[i] != want {
			t.Errorf("removed[%d] = %+v, want %+v", i, resp.Removed[i], want)
		}
	}

	wantClamped := []ClampedLine{
		{Line: Line{SKU: "A", Qty: 6, Price: 2400, TakenAt: 1600000}, RequestQty: 6, KeptQty: 4},
	}
	if len(resp.Clamped) != 1 || resp.Clamped[0] != wantClamped[0] {
		t.Fatalf("clamped = %+v, want %+v", resp.Clamped, wantClamped)
	}

	wantRepriced := []RepricedLine{
		{Line: Line{SKU: "B", Qty: 3, Price: 900, TakenAt: 2000000}, OldPrice: 800, NewPrice: 900},
		{Line: Line{SKU: "F", Qty: 1, Price: 750, TakenAt: 2000000}, OldPrice: 700, NewPrice: 750},
	}
	if len(resp.Repriced) != len(wantRepriced) {
		t.Fatalf("repriced len = %d, want %d", len(resp.Repriced), len(wantRepriced))
	}
	for i, want := range wantRepriced {
		if resp.Repriced[i] != want {
			t.Errorf("repriced[%d] = %+v, want %+v", i, resp.Repriced[i], want)
		}
	}
	if len(resp.Dropped) != 0 {
		t.Errorf("dropped = %+v, want empty", resp.Dropped)
	}

	// 随后的 GET 与响应里的 items 完全一致。
	getRec := send(t, h, http.MethodGet, "/users/u1/cart", nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET cart status = %d", getRec.Code)
	}
	gotCart := decodeBody[struct {
		Items []Line `json:"items"`
	}](t, getRec)
	assertLines(t, "GET cart", gotCart.Items, wantItems)
}

func TestMergeCartFullDropsTail(t *testing.T) {
	h, _, _, _ := newExampleHandler(t, 4)

	rec := send(t, h, http.MethodPost, "/users/u1/merge", mergeRequest{Cart: "an1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("merge status = %d, body %s", rec.Code, rec.Body.String())
	}
	resp := decodeBody[MergeResponse](t, rec)

	wantItems := []Line{
		{SKU: "A", Qty: 4, Price: 2400, TakenAt: 1600000},
		{SKU: "B", Qty: 3, Price: 900, TakenAt: 2000000},
		{SKU: "E", Qty: 3, Price: 500, TakenAt: 1990000},
		{SKU: "F", Qty: 1, Price: 750, TakenAt: 2000000},
	}
	assertLines(t, "items", resp.Items, wantItems)

	wantDropped := []DroppedLine{
		{Line: Line{SKU: "G", Qty: 1, Price: 280, TakenAt: 1395201}, Reason: "cart_full"},
	}
	if len(resp.Dropped) != 1 || resp.Dropped[0] != wantDropped[0] {
		t.Fatalf("dropped = %+v, want %+v", resp.Dropped, wantDropped)
	}
}

func TestMergeIdempotentSameUser(t *testing.T) {
	h, _, _, _ := newExampleHandler(t, 20)

	first := send(t, h, http.MethodPost, "/users/u1/merge", mergeRequest{Cart: "an1"})
	if first.Code != http.StatusOK {
		t.Fatalf("first merge status = %d", first.Code)
	}
	second := send(t, h, http.MethodPost, "/users/u1/merge", mergeRequest{Cart: "an1"})
	if second.Code != http.StatusOK {
		t.Fatalf("second merge status = %d, body %s", second.Code, second.Body.String())
	}
	if !bytes.Equal(first.Body.Bytes(), second.Body.Bytes()) {
		t.Fatalf("second response differs\nfirst:  %s\nsecond: %s", first.Body.String(), second.Body.String())
	}
	resp := decodeBody[MergeResponse](t, second)
	// A 是两车共有 sku，数量只能增加一次：2+4 截断后为 4，不会变成 8。
	if resp.Items[0].SKU != "A" || resp.Items[0].Qty != 4 {
		t.Fatalf("A after re-merge = %+v, want qty 4", resp.Items[0])
	}
}

func TestMergeConsumedByOtherUser(t *testing.T) {
	h, _, _, _ := newExampleHandler(t, 20)

	first := send(t, h, http.MethodPost, "/users/u1/merge", mergeRequest{Cart: "an1"})
	if first.Code != http.StatusOK {
		t.Fatalf("first merge status = %d", first.Code)
	}
	conflict := send(t, h, http.MethodPost, "/users/u2/merge", mergeRequest{Cart: "an1"})
	if conflict.Code != http.StatusConflict {
		t.Fatalf("other user merge status = %d, want 409", conflict.Code)
	}
	errBody := decodeBody[errorResponse](t, conflict)
	if errBody.ErrorCode != "anonymous_cart_consumed" {
		t.Fatalf("error_code = %q, want anonymous_cart_consumed", errBody.ErrorCode)
	}
	// u2 的购物车不应被创建/改动。
	cart := send(t, h, http.MethodGet, "/users/u2/cart", nil)
	if got := cart.Body.String(); got != "{\"items\":[]}\n" {
		t.Fatalf("u2 cart = %q, want empty items", got)
	}
}

func TestMergeAnonymousNotFound(t *testing.T) {
	h, _, _, _ := newExampleHandler(t, 20)
	rec := send(t, h, http.MethodPost, "/users/u1/merge", mergeRequest{Cart: "ghost"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	errBody := decodeBody[errorResponse](t, rec)
	if errBody.ErrorCode != "anonymous_cart_not_found" {
		t.Fatalf("error_code = %q", errBody.ErrorCode)
	}
}

func TestMergeMissingCartID(t *testing.T) {
	h, _, _, _ := newExampleHandler(t, 20)
	rec := send(t, h, http.MethodPost, "/users/u1/merge", mergeRequest{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestMergeCatalogErrorIsRetryable(t *testing.T) {
	h, cat, _, _ := newExampleHandler(t, 20)
	cat.failOn("E")

	failed := send(t, h, http.MethodPost, "/users/u1/merge", mergeRequest{Cart: "an1"})
	if failed.Code != http.StatusBadGateway {
		t.Fatalf("failed merge status = %d, want 502", failed.Code)
	}

	// 失败后登录车保持原样：仍是合并前的 A、B、D 三行。
	cartRec := send(t, h, http.MethodGet, "/users/u1/cart", nil)
	cart := decodeBody[struct {
		Items []Line `json:"items"`
	}](t, cartRec)
	assertLines(t, "cart after 502", cart.Items, []Line{
		{SKU: "A", Qty: 2, Price: 2500, TakenAt: 1500000},
		{SKU: "B", Qty: 1, Price: 800, TakenAt: 1000000},
		{SKU: "D", Qty: 1, Price: 15000, TakenAt: 1900000},
	})

	// 对照组：一份从未失败过的相同服务，只合并一次。
	refH, _, _, _ := newExampleHandler(t, 20)
	refRec := send(t, refH, http.MethodPost, "/users/u1/merge", mergeRequest{Cart: "an1"})
	if refRec.Code != http.StatusOK {
		t.Fatalf("reference merge status = %d", refRec.Code)
	}

	// 故障恢复后重试，结果与从未失败过完全一样。
	cat.heal("E")
	retry := send(t, h, http.MethodPost, "/users/u1/merge", mergeRequest{Cart: "an1"})
	if retry.Code != http.StatusOK {
		t.Fatalf("retry status = %d, body %s", retry.Code, retry.Body.String())
	}
	if !bytes.Equal(retry.Body.Bytes(), refRec.Body.Bytes()) {
		t.Fatalf("retry differs from no-failure reference\nretry: %s\nref:   %s",
			retry.Body.String(), refRec.Body.String())
	}
}

func TestMergeHistoryErrorIs502(t *testing.T) {
	h, _, hist, _ := newExampleHandler(t, 20)
	hist.failOn("A") // A 有限购，会触发购买历史查询
	rec := send(t, h, http.MethodPost, "/users/u1/merge", mergeRequest{Cart: "an1"})
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("history failure status = %d, want 502", rec.Code)
	}
}

func TestConcurrentMergeAppliesOnce(t *testing.T) {
	cat := newFakeCatalog()
	cat.set("X", Product{Price: 100, Limit: 0, OnShelf: true})
	clock := &fakeClock{}
	clock.set(2000000)
	svc := NewService(cat, newFakeHistory(), clock.now)
	h := NewHandler(svc)

	seedLine(t, h, cat, clock, "/users/u1/items", "X", 2, 100, 1900000)
	seedLine(t, h, cat, clock, "/anonymous/an9/items", "X", 3, 100, 1900001)

	const n = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	recs := make([]*httptest.ResponseRecorder, n)
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			<-start
			recs[i] = send(t, h, http.MethodPost, "/users/u1/merge", mergeRequest{Cart: "an9"})
		}(i)
	}
	close(start)
	wg.Wait()

	var first []byte
	for i, rec := range recs {
		if rec.Code != http.StatusOK {
			t.Fatalf("concurrent merge %d status = %d body %s", i, rec.Code, rec.Body.String())
		}
		resp := decodeBody[MergeResponse](t, rec)
		if len(resp.Items) != 1 || resp.Items[0].Qty != 5 {
			t.Fatalf("concurrent merge %d items = %+v, want single X qty 5", i, resp.Items)
		}
		if first == nil {
			first = rec.Body.Bytes()
		} else if !bytes.Equal(first, rec.Body.Bytes()) {
			t.Fatalf("response %d differs: %s vs %s", i, first, rec.Body.String())
		}
	}
	cartRec := send(t, h, http.MethodGet, "/users/u1/cart", nil)
	cart := decodeBody[struct {
		Items []Line `json:"items"`
	}](t, cartRec)
	if len(cart.Items) != 1 || cart.Items[0].Qty != 5 {
		t.Fatalf("cart after concurrent merges = %+v, want X qty 5", cart.Items)
	}
}

// gateCatalog 武装后会让每次 Lookup 先报到再阻塞，直到放行通道关闭，
// 用于把两个合并请求精确钉在“都已读到匿名车、都停在写入之前”的位置。
type gateCatalog struct {
	*fakeCatalog
	mu      sync.Mutex
	armed   bool
	arrived sync.WaitGroup
	release chan struct{}
}

func newGateCatalog() *gateCatalog {
	return &gateCatalog{fakeCatalog: newFakeCatalog(), release: make(chan struct{})}
}

func (g *gateCatalog) arm(expected int) {
	g.mu.Lock()
	g.armed = true
	g.arrived.Add(expected)
	g.mu.Unlock()
}

func (g *gateCatalog) Lookup(sku string) (Product, bool, error) {
	g.mu.Lock()
	armed := g.armed
	g.mu.Unlock()
	if armed {
		g.arrived.Done()
		<-g.release
	}
	return g.fakeCatalog.Lookup(sku)
}

func TestConcurrentMergeDifferentUsersOneWins(t *testing.T) {
	cat := newGateCatalog()
	cat.set("X", Product{Price: 100, Limit: 0, OnShelf: true})
	clock := &fakeClock{}
	clock.set(2000000)
	svc := NewService(cat, newFakeHistory(), clock.now)

	// 先在未武装状态下种好两车：u1 有 2 件，匿名车有 3 件。
	h := NewHandler(svc)
	seedLine(t, h, cat, clock, "/users/u1/items", "X", 2, 100, 1900000)
	seedLine(t, h, cat, clock, "/anonymous/an/items", "X", 3, 100, 1900001)

	cat.arm(2)
	type outcome struct {
		user string
		resp *MergeResponse
		err  error
	}
	results := make(chan outcome, 2)
	go func() {
		r, e := svc.Merge("u1", "an")
		results <- outcome{"u1", r, e}
	}()
	go func() {
		r, e := svc.Merge("u2", "an")
		results <- outcome{"u2", r, e}
	}()
	cat.arrived.Wait() // 两个请求都已进入目录查询，停在提交之前
	close(cat.release)

	var winner string
	var okCount, conflictCount int
	for i := 0; i < 2; i++ {
		o := <-results
		switch {
		case o.err == nil:
			okCount++
			winner = o.user
			// u1 原本有 2 件，胜出时合计 5；u2 原本无车，胜出时只有匿名车的 3 件。
			wantQty := 5
			if o.user == "u2" {
				wantQty = 3
			}
			if len(o.resp.Items) != 1 || o.resp.Items[0].Qty != wantQty {
				t.Fatalf("winner %s items = %+v, want X qty %d", o.user, o.resp.Items, wantQty)
			}
		case errors.Is(o.err, errAnonymousConsumed):
			conflictCount++
		default:
			t.Fatalf("unexpected err %v", o.err)
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("want exactly 1 success and 1 conflict, got %d ok %d conflict", okCount, conflictCount)
	}

	// 输家状态保持原样：u1 输了仍是合并前的 2 件；u2 输了则根本没有购物车。
	u1Cart := svc.GetUserCart("u1")
	u2Cart := svc.GetUserCart("u2")
	if winner == "u1" {
		if len(u1Cart) != 1 || u1Cart[0].Qty != 5 {
			t.Fatalf("u1 won but cart = %+v, want qty 5", u1Cart)
		}
		if len(u2Cart) != 0 {
			t.Fatalf("u2 lost but has cart %+v", u2Cart)
		}
	} else {
		if len(u1Cart) != 1 || u1Cart[0].Qty != 2 {
			t.Fatalf("u1 lost but cart changed: %+v", u1Cart)
		}
		if len(u2Cart) != 1 || u2Cart[0].Qty != 3 {
			t.Fatalf("u2 won but cart = %+v, want qty 3", u2Cart)
		}
	}
}

func TestConcurrentMergeSameUserBothPassPhaseOne(t *testing.T) {
	// 两个同用户请求都在目录查询处停住（都已通过阶段一的未消耗检查），
	// 再同时放行：一个在阶段三提交，另一个必须在阶段三拿到同一份缓存，
	// 而不是重复写入。
	cat := newGateCatalog()
	cat.set("X", Product{Price: 100, Limit: 0, OnShelf: true})
	clock := &fakeClock{}
	clock.set(2000000)
	svc := NewService(cat, newFakeHistory(), clock.now)
	h := NewHandler(svc)
	seedLine(t, h, cat, clock, "/users/u1/items", "X", 2, 100, 1900000)
	seedLine(t, h, cat, clock, "/anonymous/an/items", "X", 3, 100, 1900001)

	cat.arm(2)
	type outcome struct {
		resp *MergeResponse
		err  error
	}
	results := make(chan outcome, 2)
	for i := 0; i < 2; i++ {
		go func() {
			r, e := svc.Merge("u1", "an")
			results <- outcome{r, e}
		}()
	}
	cat.arrived.Wait()
	close(cat.release)

	first := <-results
	second := <-results
	for _, o := range []outcome{first, second} {
		if o.err != nil {
			t.Fatalf("same-user merge err = %v", o.err)
		}
		if len(o.resp.Items) != 1 || o.resp.Items[0].Qty != 5 {
			t.Fatalf("items = %+v, want X qty 5", o.resp.Items)
		}
	}
	cart := svc.GetUserCart("u1")
	if len(cart) != 1 || cart[0].Qty != 5 {
		t.Fatalf("cart = %+v, want single X qty 5", cart)
	}
}

func TestMalformedJSON(t *testing.T) {
	cat := newFakeCatalog()
	h := NewHandler(NewService(cat, newFakeHistory(), (&fakeClock{}).now))
	for _, path := range []string{
		"/users/u/items",
		"/anonymous/a/items",
		"/users/u/merge",
	} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte("{bad")))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", path, rec.Code)
		}
		if errBody := decodeBody[errorResponse](t, rec); errBody.ErrorCode != "invalid_json" {
			t.Errorf("%s: error_code = %q, want invalid_json", path, errBody.ErrorCode)
		}
	}
}

func TestWriteServiceErrorDefaultBranch(t *testing.T) {
	// 未被映射的未知错误走 500 兜底分支。
	rec := httptest.NewRecorder()
	writeServiceError(rec, errors.New("something unexpected"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	errBody := decodeBody[errorResponse](t, rec)
	if errBody.ErrorCode != "internal_error" {
		t.Fatalf("error_code = %q, want internal_error", errBody.ErrorCode)
	}
}

func TestRepriceBoundary(t *testing.T) {
	cases := []struct {
		name    string
		age     int64
		reprice bool
	}{
		{"one second fresh", 604799, false},
		{"exactly threshold", 604800, true},
		{"stale", 604801, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cat := newFakeCatalog()
			cat.set("S", Product{Price: 120, Limit: 0, OnShelf: true})
			clock := &fakeClock{}
			h := NewHandler(NewService(cat, newFakeHistory(), clock.now))
			const now int64 = 3000000
			seedLine(t, h, cat, clock, "/anonymous/a/items", "S", 1, 100, now-tc.age)
			// 恢复目录当前价，合并时重新定价应取这个价格。
			cat.setPrice("S", 120)
			clock.set(now)

			rec := send(t, h, http.MethodPost, "/users/u/merge", mergeRequest{Cart: "a"})
			if rec.Code != http.StatusOK {
				t.Fatalf("merge status = %d", rec.Code)
			}
			resp := decodeBody[MergeResponse](t, rec)
			got := resp.Items[0]
			if tc.reprice {
				if got.Price != 120 || got.TakenAt != now {
					t.Fatalf("got %+v, want repriced to 120 at %d", got, now)
				}
				if len(resp.Repriced) != 1 || resp.Repriced[0].OldPrice != 100 ||
					resp.Repriced[0].NewPrice != 120 {
					t.Fatalf("repriced = %+v", resp.Repriced)
				}
			} else {
				if got.Price != 100 || got.TakenAt != now-tc.age {
					t.Fatalf("got %+v, want snapshot kept at 100", got)
				}
				if len(resp.Repriced) != 0 {
					t.Fatalf("repriced = %+v, want empty", resp.Repriced)
				}
			}
		})
	}
}

func TestSnapshotTieKeepsUserLine(t *testing.T) {
	cat := newFakeCatalog()
	cat.set("S", Product{Price: 999, Limit: 0, OnShelf: true})
	clock := &fakeClock{}
	h := NewHandler(NewService(cat, newFakeHistory(), clock.now))
	seedLine(t, h, cat, clock, "/users/u/items", "S", 2, 100, 1500000)
	seedLine(t, h, cat, clock, "/anonymous/a/items", "S", 3, 200, 1500000)
	clock.set(1600000)

	rec := send(t, h, http.MethodPost, "/users/u/merge", mergeRequest{Cart: "a"})
	if rec.Code != http.StatusOK {
		t.Fatalf("merge status = %d", rec.Code)
	}
	resp := decodeBody[MergeResponse](t, rec)
	got := resp.Items[0]
	// 数量相加；taken_at 相同取登录用户行的价格 100，而不是匿名车的 200。
	if got.Qty != 5 || got.Price != 100 || got.TakenAt != 1500000 {
		t.Fatalf("tie result = %+v, want qty 5 price 100 taken 1500000", got)
	}
}

func TestOffShelfPrecedesLimit(t *testing.T) {
	cat := newFakeCatalog()
	// H 同时下架且限购已耗尽，原因必须是 off_shelf。
	cat.set("H", Product{Price: 10, Limit: 1, OnShelf: false})
	hist := newFakeHistory()
	hist.setPurchased("u", "H", 5)
	clock := &fakeClock{}
	h := NewHandler(NewService(cat, hist, clock.now))
	seedLine(t, h, cat, clock, "/anonymous/a/items", "H", 2, 10, 100)
	clock.set(200)

	rec := send(t, h, http.MethodPost, "/users/u/merge", mergeRequest{Cart: "a"})
	if rec.Code != http.StatusOK {
		t.Fatalf("merge status = %d", rec.Code)
	}
	resp := decodeBody[MergeResponse](t, rec)
	if len(resp.Removed) != 1 || resp.Removed[0].Reason != "off_shelf" {
		t.Fatalf("removed = %+v, want single off_shelf", resp.Removed)
	}
	if len(resp.Items) != 0 {
		t.Fatalf("items = %+v, want empty", resp.Items)
	}
}

func TestClampAndRepriceCanBothApply(t *testing.T) {
	cat := newFakeCatalog()
	// 限购 10、已购 5，剩余 5；请求 7 件，且快照已过期。
	cat.set("K", Product{Price: 300, Limit: 10, OnShelf: true})
	hist := newFakeHistory()
	hist.setPurchased("u", "K", 5)
	clock := &fakeClock{}
	h := NewHandler(NewService(cat, hist, clock.now))
	const now int64 = 3000000
	seedLine(t, h, cat, clock, "/anonymous/a/items", "K", 7, 250, now-604800)
	// 恢复目录当前价，快照失效后按它重新定价。
	cat.setPrice("K", 300)
	clock.set(now)

	rec := send(t, h, http.MethodPost, "/users/u/merge", mergeRequest{Cart: "a"})
	if rec.Code != http.StatusOK {
		t.Fatalf("merge status = %d", rec.Code)
	}
	resp := decodeBody[MergeResponse](t, rec)
	if len(resp.Clamped) != 1 || resp.Clamped[0].RequestQty != 7 || resp.Clamped[0].KeptQty != 5 {
		t.Fatalf("clamped = %+v", resp.Clamped)
	}
	if len(resp.Repriced) != 1 || resp.Repriced[0].OldPrice != 250 || resp.Repriced[0].NewPrice != 300 {
		t.Fatalf("repriced = %+v", resp.Repriced)
	}
	got := resp.Items[0]
	if got.Qty != 5 || got.Price != 300 || got.TakenAt != now {
		t.Fatalf("final line = %+v, want qty 5 price 300 taken %d", got, now)
	}
}

func TestAddItemValidationAndAccumulation(t *testing.T) {
	cat := newFakeCatalog()
	cat.set("S1", Product{Price: 100, Limit: 0, OnShelf: true})
	cat.set("S2", Product{Price: 200, Limit: 0, OnShelf: true})
	clock := &fakeClock{}
	h := NewHandler(NewService(cat, newFakeHistory(), clock.now))

	// 未知 sku → 404
	rec := send(t, h, http.MethodPost, "/anonymous/a/items", itemRequest{SKU: "nope", Qty: 1})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown sku status = %d, want 404", rec.Code)
	}
	if errBody := decodeBody[errorResponse](t, rec); errBody.ErrorCode != "sku_not_found" {
		t.Fatalf("error_code = %q", errBody.ErrorCode)
	}

	// 数量不大于 0 → 422
	for _, q := range []int{0, -3} {
		rec := send(t, h, http.MethodPost, "/anonymous/a/items", itemRequest{SKU: "S1", Qty: q})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("qty %d status = %d, want 422", q, rec.Code)
		}
	}

	// 非法 JSON → 400
	req := httptest.NewRequest(http.MethodPost, "/anonymous/a/items", bytes.NewReader([]byte("{bad")))
	rawRec := httptest.NewRecorder()
	h.ServeHTTP(rawRec, req)
	if rawRec.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", rawRec.Code)
	}

	// 第一次加入即创建购物车；同 sku 再加入数量累加、快照刷新、位置不变。
	clock.set(1000)
	seedLine(t, h, cat, clock, "/users/u/items", "S1", 2, 100, 1000)
	seedLine(t, h, cat, clock, "/users/u/items", "S2", 1, 200, 1001)
	cat.setPrice("S1", 150)
	clock.set(2000)
	rec = send(t, h, http.MethodPost, "/users/u/items", itemRequest{SKU: "S1", Qty: 3})
	if rec.Code != http.StatusOK {
		t.Fatalf("accumulate status = %d", rec.Code)
	}
	line := decodeBody[Line](t, rec)
	if line.Qty != 5 || line.Price != 150 || line.TakenAt != 2000 {
		t.Fatalf("accumulated line = %+v, want qty 5 price 150 taken 2000", line)
	}
	cartRec := send(t, h, http.MethodGet, "/users/u/cart", nil)
	cart := decodeBody[struct {
		Items []Line `json:"items"`
	}](t, cartRec)
	// S1 仍排在 S2 前面，位置保持不变。
	assertLines(t, "cart order", cart.Items, []Line{
		{SKU: "S1", Qty: 5, Price: 150, TakenAt: 2000},
		{SKU: "S2", Qty: 1, Price: 200, TakenAt: 1001},
	})
}

func TestUserItemValidationAndCatalogFailure(t *testing.T) {
	cat := newFakeCatalog()
	cat.set("S1", Product{Price: 100, Limit: 0, OnShelf: true})
	clock := &fakeClock{}
	h := NewHandler(NewService(cat, newFakeHistory(), clock.now))

	// 登录车接口的 404 与 422 与匿名车接口行为一致。
	rec := send(t, h, http.MethodPost, "/users/u/items", itemRequest{SKU: "nope", Qty: 1})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown sku status = %d, want 404", rec.Code)
	}
	rec = send(t, h, http.MethodPost, "/users/u/items", itemRequest{SKU: "S1", Qty: 0})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("zero qty status = %d, want 422", rec.Code)
	}

	// 目录查询在加入时出错 → 502，购物车未被创建。
	cat.failOn("S1")
	rec = send(t, h, http.MethodPost, "/users/u/items", itemRequest{SKU: "S1", Qty: 1})
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("catalog failure status = %d, want 502", rec.Code)
	}
	cart := send(t, h, http.MethodGet, "/users/u/cart", nil)
	if got := cart.Body.String(); got != "{\"items\":[]}\n" {
		t.Fatalf("cart after failed add = %q, want empty", got)
	}
}

func TestEmptyListsSerializeAsArrays(t *testing.T) {
	cat := newFakeCatalog()
	cat.set("S", Product{Price: 100, Limit: 0, OnShelf: true})
	clock := &fakeClock{}
	h := NewHandler(NewService(cat, newFakeHistory(), clock.now))
	seedLine(t, h, cat, clock, "/anonymous/a/items", "S", 1, 100, 1000)
	clock.set(2000)

	rec := send(t, h, http.MethodPost, "/users/u/merge", mergeRequest{Cart: "a"})
	if rec.Code != http.StatusOK {
		t.Fatalf("merge status = %d", rec.Code)
	}
	raw := rec.Body.String()
	for _, key := range []string{`"removed":[]`, `"clamped":[]`, `"repriced":[]`, `"dropped":[]`} {
		if !bytes.Contains(rec.Body.Bytes(), []byte(key)) {
			t.Errorf("body missing %s: %s", key, raw)
		}
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("null")) {
		t.Errorf("body contains null: %s", raw)
	}
}

func TestOrderingUserFirstThenAnonOnly(t *testing.T) {
	cat := newFakeCatalog()
	for _, sku := range []string{"U1", "U2", "A1", "A2"} {
		cat.set(sku, Product{Price: 10, Limit: 0, OnShelf: true})
	}
	clock := &fakeClock{}
	h := NewHandler(NewService(cat, newFakeHistory(), clock.now))
	seedLine(t, h, cat, clock, "/users/u/items", "U1", 1, 10, 100)
	seedLine(t, h, cat, clock, "/users/u/items", "U2", 1, 10, 101)
	seedLine(t, h, cat, clock, "/anonymous/a/items", "A1", 1, 10, 102)
	seedLine(t, h, cat, clock, "/anonymous/a/items", "A2", 1, 10, 103)
	clock.set(200)

	rec := send(t, h, http.MethodPost, "/users/u/merge", mergeRequest{Cart: "a"})
	if rec.Code != http.StatusOK {
		t.Fatalf("merge status = %d", rec.Code)
	}
	resp := decodeBody[MergeResponse](t, rec)
	gotSKUs := make([]string, len(resp.Items))
	for i, l := range resp.Items {
		gotSKUs[i] = l.SKU
	}
	want := []string{"U1", "U2", "A1", "A2"}
	if len(gotSKUs) != len(want) {
		t.Fatalf("order = %v, want %v", gotSKUs, want)
	}
	for i := range want {
		if gotSKUs[i] != want[i] {
			t.Fatalf("order = %v, want %v", gotSKUs, want)
		}
	}
}

func TestAnonymousCartFieldAlias(t *testing.T) {
	cat := newFakeCatalog()
	cat.set("S", Product{Price: 100, Limit: 0, OnShelf: true})
	clock := &fakeClock{}
	h := NewHandler(NewService(cat, newFakeHistory(), clock.now))
	seedLine(t, h, cat, clock, "/anonymous/a/items", "S", 1, 100, 100)
	clock.set(200)

	rec := send(t, h, http.MethodPost, "/users/u/merge",
		map[string]string{"anonymous_cart": "a"})
	if rec.Code != http.StatusOK {
		t.Fatalf("alias merge status = %d, body %s", rec.Code, rec.Body.String())
	}
}

func assertLines(t *testing.T, label string, got, want []Line) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s len = %d, want %d\ngot:  %+v\nwant: %+v", label, len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s[%d] = %+v, want %+v", label, i, got[i], want[i])
		}
	}
}

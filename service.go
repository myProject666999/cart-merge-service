package cartmerge

import (
	"errors"
	"sync"
)

// Product 是目录中单个 sku 的当前状态。价格单位为整数分；
// Limit 为每人限购件数，0 表示不限购；OnShelf 为 false 表示已下架。
type Product struct {
	Price   int
	Limit   int
	OnShelf bool
}

// Catalog 是商品目录接口，合并与加入商品时只读取它。
type Catalog interface {
	// Lookup 返回某个 sku 的当前目录信息。第二个返回值为 false 表示
	// sku 不在目录里（加入商品接口据此返回 404）。
	Lookup(sku string) (Product, bool, error)
}

// PurchaseHistory 是购买历史接口，仅在合并时用来计算剩余可买量。
type PurchaseHistory interface {
	// Purchased 返回某用户对某 sku 已经买过的件数。
	Purchased(user, sku string) (int, error)
}

// Clock 返回当前时间的 Unix 秒数。
type Clock func() int64

// snapshotMaxAge 是价格快照的有效期（秒）：当前时间减 taken_at 达到
// 604800 秒即失效，重新定价；再晚一秒（604799）仍保留快照价。
const snapshotMaxAge int64 = 604800

// defaultMaxLines 是构造参数缺省时购物车最多容纳的行数。
const defaultMaxLines = 20

// 业务错误，handler 层据此映射 HTTP 状态码与错误码。
var (
	// errSKUNotFound：加入商品时 sku 不在目录里。
	errSKUNotFound = errors.New("sku not found")
	// errInvalidQty：加入商品时数量不大于 0。
	errInvalidQty = errors.New("qty must be positive")
	// errAnonymousNotFound：合并的匿名车编号不存在。
	errAnonymousNotFound = errors.New("anonymous cart not found")
	// errAnonymousConsumed：匿名车已被另一个用户合并消耗。
	errAnonymousConsumed = errors.New("anonymous cart already consumed")
	// errCatalogUnavailable：目录或购买历史查询出错，合并可整体重试。
	errCatalogUnavailable = errors.New("catalog unavailable")
)

// anonymousCart 保存匿名车的当前行，以及它被合并消耗后的状态。
// 被消耗后不删除、不清空：cached 缓存首次合并的完整响应，供同一用户
// 用同一编号再次合并时原样返回；consumedBy 记录消耗者，供 409 判定。
type anonymousCart struct {
	lines      []Line
	consumed   bool
	consumedBy string
	cached     *MergeResponse
}

// Service 持有全部购物车数据与三个外部接口，是并发安全的。
type Service struct {
	catalog  Catalog
	history  PurchaseHistory
	clock    Clock
	maxLines int

	mu        sync.Mutex
	users     map[string]*Cart
	anonymous map[string]*anonymousCart
}

// Option 用于覆盖 Service 的默认构造参数。
type Option func(*Service)

// WithMaxLines 覆盖购物车最大行数，小于 1 的值会被忽略。
func WithMaxLines(n int) Option {
	return func(s *Service) {
		if n >= 1 {
			s.maxLines = n
		}
	}
}

// NewService 创建购物车服务。
func NewService(catalog Catalog, history PurchaseHistory, clock Clock, opts ...Option) *Service {
	s := &Service{
		catalog:   catalog,
		history:   history,
		clock:     clock,
		maxLines:  defaultMaxLines,
		users:     make(map[string]*Cart),
		anonymous: make(map[string]*anonymousCart),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// AddUserItem 向登录用户的购物车加入商品。购物车不存在时在第一次加入时创建。
func (s *Service) AddUserItem(user, sku string, qty int) (Line, error) {
	product, err := s.resolveProduct(sku, qty)
	if err != nil {
		return Line{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cart := s.users[user]
	if cart == nil {
		cart = newCart()
		s.users[user] = cart
	}
	return cart.add(sku, qty, product.Price, s.clock()), nil
}

// AddAnonymousItem 向匿名购物车加入商品，行为与登录车一致。
func (s *Service) AddAnonymousItem(cartID, sku string, qty int) (Line, error) {
	product, err := s.resolveProduct(sku, qty)
	if err != nil {
		return Line{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	anon := s.anonymous[cartID]
	if anon == nil {
		anon = &anonymousCart{lines: []Line{}}
		s.anonymous[cartID] = anon
	}
	// 通过临时 Cart 复用同一套累加/刷新逻辑，再把可能因追加而扩容的
	// 切片写回匿名车，保证存储与行列表始终是同一份数据。
	wrapper := &Cart{Lines: anon.lines}
	line := wrapper.add(sku, qty, product.Price, s.clock())
	anon.lines = wrapper.Lines
	return line, nil
}

// resolveProduct 执行加入商品前的公共校验：数量必须为正，sku 必须在目录中。
// 注意加入接口不检查限购，已购件数只在合并时参与计算。
func (s *Service) resolveProduct(sku string, qty int) (Product, error) {
	if qty <= 0 {
		return Product{}, errInvalidQty
	}
	product, ok, err := s.catalog.Lookup(sku)
	if err != nil {
		return Product{}, errCatalogUnavailable
	}
	if !ok {
		return Product{}, errSKUNotFound
	}
	return product, nil
}

// GetUserCart 返回登录用户购物车行的副本；用户尚无购物车时返回空列表。
func (s *Service) GetUserCart(user string) []Line {
	s.mu.Lock()
	defer s.mu.Unlock()
	cart := s.users[user]
	if cart == nil {
		return []Line{}
	}
	return copyLines(cart.Lines)
}

// Merge 把匿名购物车合并进登录用户的购物车。
//
// 并发与重试语义：
//   - 同一匿名车同一用户的两次合并，第二次原样返回首次缓存的响应，数量不翻倍；
//   - 匿名车已被其他用户消耗时返回 errAnonymousConsumed（HTTP 409）；
//   - 目录查询失败时返回 errCatalogUnavailable（HTTP 502），两车均不变，可重试；
//   - 两个并发请求合并同一匿名车与同一用户时，靠消耗标记串行化，
//     每个 sku 的数量只增加一次，两个响应完全相同。
func (s *Service) Merge(user, cartID string) (*MergeResponse, error) {
	// 阶段一：锁内读取匿名车状态。消耗态在这里直接定案，
	// 未消耗则拷贝出行，锁外完成全部目录/历史查询（慢调用不持锁）。
	s.mu.Lock()
	anon := s.anonymous[cartID]
	if anon == nil {
		s.mu.Unlock()
		return nil, errAnonymousNotFound
	}
	if anon.consumed {
		cached := anon.cached
		owner := anon.consumedBy
		s.mu.Unlock()
		if owner == user && cached != nil {
			return cached, nil
		}
		return nil, errAnonymousConsumed
	}
	anonLines := copyLines(anon.lines)
	var userLines []Line
	if cart := s.users[user]; cart != nil {
		userLines = copyLines(cart.Lines)
	} else {
		userLines = []Line{}
	}
	s.mu.Unlock()

	// 阶段二：锁外做合并计算，期间会访问目录与购买历史。
	resp, err := s.computeMerge(user, userLines, anonLines)
	if err != nil {
		// 尚未写入任何状态，两车保持原样，调用方可以原样重试。
		return nil, err
	}

	// 阶段三：锁内复核消耗标记后提交。并发的另一个请求若已先提交，
	// 这里会看到 consumed=true：同一用户则返回它缓存的同一份响应，
	// 不同用户则 409；无论哪种情况本请求都不会再次改动登录车。
	s.mu.Lock()
	defer s.mu.Unlock()
	if anon.consumed {
		if anon.consumedBy == user && anon.cached != nil {
			return anon.cached, nil
		}
		return nil, errAnonymousConsumed
	}
	merged := &Cart{Lines: resp.Items}
	s.users[user] = merged
	anon.consumed = true
	anon.consumedBy = user
	anon.cached = resp
	return resp, nil
}

// computeMerge 执行纯计算部分的合并规则，不触碰任何共享状态。
func (s *Service) computeMerge(user string, userLines, anonLines []Line) (*MergeResponse, error) {
	now := s.clock()

	// 1) 构造候选行：登录车原有行按原顺序在前；匿名车独有行按匿名车
	//    顺序追加在后；同一 sku 数量相加，快照取 taken_at 较晚的一行，
	//    时间相同时取登录用户那一行。
	type candidate struct {
		line   Line
		reqQty int // 合并后的请求数量，clamped 时用于回填 requested_qty
	}
	candidates := make([]candidate, 0, len(userLines)+len(anonLines))
	indexBySKU := make(map[string]int)
	for _, l := range userLines {
		indexBySKU[l.SKU] = len(candidates)
		candidates = append(candidates, candidate{line: l, reqQty: l.Qty})
	}
	for _, l := range anonLines {
		if idx, ok := indexBySKU[l.SKU]; ok {
			c := &candidates[idx]
			c.reqQty += l.Qty
			c.line.Qty = c.reqQty
			if l.TakenAt > c.line.TakenAt {
				// 仅匿名行更晚时才覆盖；相等或更早都保留登录车行，
				// 因此 taken_at 相同时天然取登录用户这一行。
				c.line.Price = l.Price
				c.line.TakenAt = l.TakenAt
			}
		} else {
			indexBySKU[l.SKU] = len(candidates)
			candidates = append(candidates, candidate{line: l, reqQty: l.Qty})
		}
	}

	resp := &MergeResponse{
		Items:    []Line{},
		Removed:  []RemovedLine{},
		Clamped:  []ClampedLine{},
		Repriced: []RepricedLine{},
		Dropped:  []DroppedLine{},
	}

	// 2) 逐行过检：下架先于限购，再做限购截断，最后判定快照是否失效。
	survivors := make([]Line, 0, len(candidates))
	for _, c := range candidates {
		line := c.line
		product, ok, err := s.catalog.Lookup(line.SKU)
		if err != nil {
			return nil, errCatalogUnavailable
		}
		// 目录里查不到的 sku 与下架等价处理。
		if !ok || !product.OnShelf {
			resp.Removed = append(resp.Removed, RemovedLine{
				Line:   line,
				Reason: "off_shelf",
			})
			continue
		}

		// 限购：剩余可买量 = 限购件数 - 已购件数；限购为 0 时没有上限。
		if product.Limit > 0 {
			purchased, err := s.history.Purchased(user, line.SKU)
			if err != nil {
				return nil, errCatalogUnavailable
			}
			remaining := product.Limit - purchased
			if remaining <= 0 {
				resp.Removed = append(resp.Removed, RemovedLine{
					Line:   line,
					Reason: "limit_exhausted",
				})
				continue
			}
			if line.Qty > remaining {
				resp.Clamped = append(resp.Clamped, ClampedLine{
					Line:       line,
					RequestQty: c.reqQty,
					KeptQty:    remaining,
				})
				line.Qty = remaining
			}
		}

		// 快照失效：针对合并选出的那个快照判定。达到 604800 秒即失效，
		// 改用目录当前价并把 taken_at 刷新为当前时间。
		if now-line.TakenAt >= snapshotMaxAge {
			oldPrice := line.Price
			line.Price = product.Price
			line.TakenAt = now
			resp.Repriced = append(resp.Repriced, RepricedLine{
				Line:     line,
				OldPrice: oldPrice,
				NewPrice: product.Price,
			})
		}

		survivors = append(survivors, line)
	}

	// 3) 行数上限：被拿掉的行不占名额；存活行超出上限时，排在最后的
	//    多余行按顺序丢弃，记入 dropped，原因 cart_full。
	if len(survivors) > s.maxLines {
		dropped := survivors[s.maxLines:]
		survivors = survivors[:s.maxLines]
		for _, line := range dropped {
			resp.Dropped = append(resp.Dropped, DroppedLine{
				Line:   line,
				Reason: "cart_full",
			})
		}
	}

	resp.Items = survivors
	return resp, nil
}

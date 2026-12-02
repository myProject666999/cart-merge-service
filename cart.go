package cartmerge

// Line 是购物车中的一行。Price 为加入或刷新那一刻目录给出的整数分单价，
// TakenAt 是该快照的拍摄时间（Unix 秒）。
type Line struct {
	SKU     string `json:"sku"`
	Qty     int    `json:"qty"`
	Price   int    `json:"price"`
	TakenAt int64  `json:"taken_at"`
}

// Cart 是一只有顺序的购物车，行按加入顺序保存。
type Cart struct {
	Lines []Line
}

// newCart 创建一只空购物车。
func newCart() *Cart {
	return &Cart{Lines: []Line{}}
}

// add 把 qty 件 sku 放入购物车：同一 sku 数量累加，并把价格快照与
// taken_at 刷新为当前值，行的位置保持不变；新 sku 追加到末尾。
func (c *Cart) add(sku string, qty, price int, takenAt int64) Line {
	for i := range c.Lines {
		if c.Lines[i].SKU == sku {
			c.Lines[i].Qty += qty
			c.Lines[i].Price = price
			c.Lines[i].TakenAt = takenAt
			return c.Lines[i]
		}
	}
	line := Line{SKU: sku, Qty: qty, Price: price, TakenAt: takenAt}
	c.Lines = append(c.Lines, line)
	return line
}

// copyLines 深拷贝一份行切片，保证锁外读取到的数据与存储内部互不影响。
func copyLines(lines []Line) []Line {
	out := make([]Line, len(lines))
	copy(out, lines)
	return out
}

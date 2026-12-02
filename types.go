package cartmerge

// MergeResponse 是 POST /users/{user}/merge 的返回：合并后的完整购物车，
// 以及四类处置明细。所有列表在没有内容时也序列化为 [] 而不是 null。
type MergeResponse struct {
	Items    []Line         `json:"items"`
	Removed  []RemovedLine  `json:"removed"`
	Clamped  []ClampedLine  `json:"clamped"`
	Repriced []RepricedLine `json:"repriced"`
	Dropped  []DroppedLine  `json:"dropped"`
}

// RemovedLine 描述被拿掉的行：下架（off_shelf）或限购已耗尽（limit_exhausted）。
type RemovedLine struct {
	Line
	Reason string `json:"reason"`
}

// ClampedLine 描述因超出剩余可买量而被截断的行，RequestQty 为合并后的
// 请求数量，KeptQty 为实际保留的数量。
type ClampedLine struct {
	Line
	RequestQty int `json:"requested_qty"`
	KeptQty    int `json:"kept_qty"`
}

// RepricedLine 描述价格快照失效后按目录当前价重新定价的行，
// OldPrice/NewPrice 分别为新旧单价；内嵌 Line 携带新价格与刷新后的 taken_at。
type RepricedLine struct {
	Line
	OldPrice int `json:"old_price"`
	NewPrice int `json:"new_price"`
}

// DroppedLine 描述因购物车行数达到上限而被丢弃的行，原因固定为 cart_full。
type DroppedLine struct {
	Line
	Reason string `json:"reason"`
}

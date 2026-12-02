package cartmerge

import (
	"encoding/json"
	"errors"
	"net/http"
)

// itemRequest 是两个加入商品接口共用的请求体。
type itemRequest struct {
	SKU string `json:"sku"`
	Qty int    `json:"qty"`
}

// mergeRequest 是合并接口的请求体，匿名车编号只收这一个参数。
// 同时接受 cart 与 anonymous_cart 两个字段名，cart 为首选。
type mergeRequest struct {
	Cart          string `json:"cart"`
	AnonymousCart string `json:"anonymous_cart"`
}

// errorResponse 是所有错误响应的统一形状。
type errorResponse struct {
	ErrorCode string `json:"error_code"`
	Message   string `json:"message"`
}

// Handler 把 Service 暴露为 net/http 处理器，无任何外部依赖。
type Handler struct {
	svc *Service
	mux *http.ServeMux
}

// NewHandler 构造注册好全部路由的处理器。
func NewHandler(svc *Service) *Handler {
	h := &Handler{
		svc: svc,
		mux: http.NewServeMux(),
	}
	h.mux.HandleFunc("POST /anonymous/{cart}/items", h.addAnonymousItem)
	h.mux.HandleFunc("POST /users/{user}/items", h.addUserItem)
	h.mux.HandleFunc("GET /users/{user}/cart", h.getUserCart)
	h.mux.HandleFunc("POST /users/{user}/merge", h.merge)
	return h
}

// ServeHTTP 实现 http.Handler。
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mux.ServeHTTP(w, r)
}

// addAnonymousItem 处理 POST /anonymous/{cart}/items。
func (h *Handler) addAnonymousItem(w http.ResponseWriter, r *http.Request) {
	var req itemRequest
	if !decode(w, r, &req) {
		return
	}
	line, err := h.svc.AddAnonymousItem(r.PathValue("cart"), req.SKU, req.Qty)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, line)
}

// addUserItem 处理 POST /users/{user}/items。
func (h *Handler) addUserItem(w http.ResponseWriter, r *http.Request) {
	var req itemRequest
	if !decode(w, r, &req) {
		return
	}
	line, err := h.svc.AddUserItem(r.PathValue("user"), req.SKU, req.Qty)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, line)
}

// getUserCart 处理 GET /users/{user}/cart。
func (h *Handler) getUserCart(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, struct {
		Items []Line `json:"items"`
	}{
		Items: h.svc.GetUserCart(r.PathValue("user")),
	})
}

// merge 处理 POST /users/{user}/merge。
func (h *Handler) merge(w http.ResponseWriter, r *http.Request) {
	var req mergeRequest
	if !decode(w, r, &req) {
		return
	}
	cartID := req.Cart
	if cartID == "" {
		cartID = req.AnonymousCart
	}
	if cartID == "" {
		writeError(w, http.StatusBadRequest, "missing_anonymous_cart",
			"anonymous cart id is required")
		return
	}
	resp, err := h.svc.Merge(r.PathValue("user"), cartID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// decode 解析 JSON 请求体，失败时直接写出 400 并返回 false。
func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
		return false
	}
	return true
}

// writeServiceError 把 Service 的哨兵错误映射为约定的状态码与错误码。
func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errSKUNotFound):
		writeError(w, http.StatusNotFound, "sku_not_found", err.Error())
	case errors.Is(err, errInvalidQty):
		writeError(w, http.StatusUnprocessableEntity, "invalid_qty", err.Error())
	case errors.Is(err, errAnonymousNotFound):
		writeError(w, http.StatusNotFound, "anonymous_cart_not_found", err.Error())
	case errors.Is(err, errAnonymousConsumed):
		// 错误码按需求固定为 anonymous_cart_consumed。
		writeError(w, http.StatusConflict, "anonymous_cart_consumed", err.Error())
	case errors.Is(err, errCatalogUnavailable):
		writeError(w, http.StatusBadGateway, "catalog_unavailable", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
	}
}

// writeJSON 写出 JSON 响应。
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// writeError 写出统一形状的错误响应。
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorResponse{ErrorCode: code, Message: message})
}

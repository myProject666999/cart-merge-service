# cart-merge-service

Go 1.27 + 标准库 `net/http` 实现的购物车合并服务，无外部依赖。目录、购买历史、
时钟均以接口注入，测试用内存实现替换，请求直接喂给处理器。

## 接口

| 方法与路径 | 说明 |
| --- | --- |
| `POST /anonymous/{cart}/items` | 匿名车加入商品，body `{"sku","qty"}`，首次加入自动建车 |
| `POST /users/{user}/items` | 登录车加入商品，规则同上 |
| `GET /users/{user}/cart` | 返回登录用户购物车 `{"items":[...]}` |
| `POST /users/{user}/merge` | 合并匿名车，body `{"cart":"<匿名车编号>"}` |

加入商品：未知 sku 返回 404，数量不大于 0 返回 422；同一 sku 再次加入数量累加，
价格快照与 `taken_at` 刷新为当前值，行位置不变。加入接口不检查限购。

合并响应：

```json
{
  "items":    [ { "sku", "qty", "price", "taken_at" } ],
  "removed":  [ { "sku", "qty", "price", "taken_at", "reason" } ],
  "clamped":  [ { "sku", "qty", "price", "taken_at", "requested_qty", "kept_qty" } ],
  "repriced": [ { "sku", "qty", "price", "taken_at", "old_price", "new_price" } ],
  "dropped":  [ { "sku", "qty", "price", "taken_at", "reason" } ]
}
```

各列表按 sku 出现先后排序，无内容时输出空数组。状态码：匿名车不存在 404；
已被其他用户消耗 409（错误码 `anonymous_cart_consumed`）；目录/历史查询失败 502，
两车保持原样可重试，重试结果与从未失败一致。最大行数由 `WithMaxLines` 构造参数
给出，默认 20。

## 文件

- `cart.go`：购物车行结构与有序累加逻辑
- `service.go`：三个外部接口、合并引擎、并发与重试控制
- `handler.go`：HTTP 路由、请求解码与错误映射
- `types.go`：合并响应类型
- `merge_notes.md`：快照为何取 `taken_at` 较晚者而非低价者的说明
- `service_test.go`：规则、边界、幂等、502 重试与并发测试

## 测试

```bash
go test ./... -race -count=1
```

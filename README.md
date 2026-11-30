# batch53-go-game-other2-02 / store_order_reconciler

模块路径：`gsb/batch53-go-game-other2-02`
包名：`task`
实现文件：`store_order_reconciler.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-other2-02` 导入实现）

## 题面

周三凌晨活动开售，客服收到两类工单：同一笔订单的支付回执重复投递三次，发货记录却只有一条；另一笔订单回执金额比订单少了一元，系统照样发货，对账才发现。还有玩家在退款入口连点两次，第二次报错，渠道侧却已经退了两笔。问题集中在模块 gsb/batch53-go-game-other2-02 的 store_order_reconciler.go，包名 task，类型 StoreOrderReconciler，测试经 gsb/batch53-go-game-other2-02 导入。请把这套订单与回执的对账链路修到可用。

关键方法签名保持如下：NewStoreOrderReconciler(config ReconcileConfig) *StoreOrderReconciler；CreateOrder(order Order) error；ApplyReceipt(receipt Receipt) (Result, error)；Deliver(orderID string) error；Refund(orderID string, amount int64) error；Reconcile(platform string) ([]Mismatch, error)；State(orderID string) (OrderState, error)；Orders() []string；Receipt(receiptID string) (Receipt, bool)；Snapshot() ([]byte, error)；Restore([]byte) error。

需要修好的行为：

1. 建单校验订单标识、玩家标识、商品标识、币种非空白，金额必须大于零，创建时刻不能为零，截止时刻必须晚于创建时刻；标识重复报错，失败建单不留记录。
2. 订单数按配置上限硬顶，未配置的用默认值；超出上限整笔拒绝，不能先写入再淘汰。
3. 回执按渠道交易号去重，同一订单重复回执幂等，重复投递不改变已收金额、发货次数与退款金额。
4. 回执标识、订单号、渠道标识、币种为空，金额不大于零或支付时刻为零都要拒绝；字段齐全后订单号必须存在，失败回执不得占用交易号。
5. 回执的金额、币种、商品与订单不一致时进入差异归集，返回差异结果并记录差异条目，不得直接发货，也不得把订单置为已支付。
6. 一致的回执把订单置为已支付，记录已收金额与回执条数；同一订单已支付后收到第二条不同交易号的有效回执，按差异处理而不是重复计入。
7. 发货只接受已支付订单，未支付、过期、已退款都拒绝；同一订单只发一次货，重复发货报错且发货次数保持为一。
8. Refund 的退款金额必须大于零，且只针对已发货金额，单笔与累计退款都不得超过已发货金额与尚未退回的余额；同一订单同一退款金额重复提交按幂等处理，累计退款不重复增加；新的超额退款请求拒绝，已退金额不得变成负数。
9. 回执晚于订单截止时刻时按配置策略处理：补发策略下回执视为有效并当场完成一次发货；退回策略下按回执金额原路退回，订单进入已退款且不发货；未配置策略按补发处理。
10. 差异按渠道归集，Reconcile 只返回指定渠道的差异条目，渠道标识为空报错；没有差异时返回空列表；差异条目上限按配置硬顶，超出淘汰最旧。
11. State 要给出订单状态、是否过期、已收金额、已发货金额、已退款金额、回执与发货次数，未知订单报错；Orders 返回全部订单标识并按升序排列。
12. 快照要保存订单、回执、发货、退款与差异，恢复后已发货订单不能二次发货、已退款金额不丢；损坏载荷拒绝且不破坏当前状态。

硬性约束：建单、应用回执、发货、退款与差异归集在同一临界区内完成，同一订单的并发发货只能有一个成功者，已发货金额与退款金额在任何路径都不得变成负数；快照必须原子读取，恢复要么全成要么全不成，重启后回执去重关系与发货记录不得丢失；订单数、回执数、差异数都是硬上限。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发发货与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

# batch53-go-safety-net2-05 / gnmi_subscription_guard

模块路径：`gsb/batch53-go-safety-net2-05`
包名：`task`
实现文件：`gnmi_subscription_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-net2-05` 导入实现）

## 题面

网络运维在凌晨发现几条 gNMI 订阅把整台设备的配置都推了出来，明明只申请了接口状态，却连系统凭据和路由策略都出现在流里；同一订阅方重复建立相同请求时，服务端每次都新建一条订阅，序列号从零重来；设备断线重连后，旧订阅编号被回收，迟到的更新又贴到了新订阅上。问题落点在模块 gsb/batch53-go-safety-net2-05 的 gnmi_subscription_guard.go，包名为 task，类型 GnmiSubscriptionGuard。该类型按订阅方身份校验请求路径是否落在授权子树内，建立订阅后按序号推送更新，并处理同步完成、取消与断线重连。

关键方法保持如下签名：
NewGnmiSubscriptionGuard(limits Limits) *GnmiSubscriptionGuard
GrantSubtree(subscriber, subtree string) error
Authorized(subscriber, path string) bool
Subscribe(req SubscribeRequest) (SubscriptionInfo, error)
CompleteSync(id string) (SyncOutcome, error)
PushUpdate(update Update) (PushOutcome, error)
Cancel(id string, reason string) (CancelOutcome, error)
Reconnect(subscriber string) (int, error)
Lookup(id string) (SubscriptionInfo, bool)
Subscriptions(subscriber string) []SubscriptionInfo
Pending(id string) (int, error)
Stats() SubscriptionStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1、订阅方为空白、授权子树为空或不以斜杠开头时，授权操作返回 ErrInvalidSubscriber 或 ErrInvalidPath；未授权的订阅方不得继承别人的子树。
2、订阅请求必须带订阅方、请求标识与至少一条路径；订阅方为空返回 ErrInvalidSubscriber，请求标识为空返回 ErrInvalidRequest，路径为空或不以斜杠开头返回 ErrInvalidPath。
3、每条请求路径都必须落在该订阅方已授权的子树内，越界返回 ErrUnauthorizedPath，整条订阅不建立；授权前缀按路径段比较，/interfaces 不能覆盖 /interfacesExtra。
4、通配路径展开后跨越授权子树边界时必须整条拒绝，不能只保留落在边界内的部分，也不能把通配符当成任意深度穿透。
5、同一订阅方的并发订阅数与单订阅路径条数都受硬上限约束，分别返回 ErrSubscriptionLimit 与 ErrPathLimit；超限只拒绝新订阅，已激活订阅继续可用。
6、同一订阅方、同一请求标识、同一路径集合的重复订阅按幂等处理，返回同一订阅标识且只占一个名额；请求标识相同但路径集合不同时按新订阅处理。
7、新订阅从同步中开始，同步完成前不算激活；完成同步后转为已激活并记录已推送序号，重复确认要返回与当前状态一致的结果。
8、更新只能推给已激活的订阅；序号必须严格等于上一条加一，跳号返回 ErrSequenceGap，重复序号返回 ErrSequenceConflict，两种情况都不改动已推送序号。
9、同步完成前到达的更新是否缓存、缓存上限与超限处置必须明确且一致，不能在同步完成时把缓存悄悄丢掉或重复投递。
10、取消订阅要释放订阅标识并返回回收结果，重复取消返回 ErrSubscriptionNotFound；取消后该标识上的迟到更新必须丢弃。
11、断线重连按订阅方清理其全部订阅并返回条数，不得影响其他订阅方；订阅标识回收后重启恢复要能区分新旧代际。
12、快照要保存授权子树、订阅标识、状态、代际与已推送序号，恢复后继续按原序号推进；载荷损坏返回 ErrBadSnapshot 且不破坏现有订阅。

硬性约束：同一订阅方内的订阅建立、路径授权、更新推送与取消必须按序结算，并发推送同一订阅不能出现两个相同序号同时成功；快照必须原子读取，恢复要么全成要么全不成，重启后订阅代际与已推送序号不得丢失；并发订阅数、路径条数与同步前缓存条数都是硬边界，不能靠追加记录绕过。

验收：在包目录执行 go test ./...，仓库自带的十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；通配授权、同步缓存与重连续号请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

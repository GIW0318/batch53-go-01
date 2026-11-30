# batch53-go-safety-net-01

- 模块路径：`gsb/batch53-go-safety-net-01`
- 包名：`task`
- 实现文件：`diameter_peer_arbiter.go`
- 测试文件：`tests/test_diameter_peer_arbiter_test.go`（恰好 15 条用例）

## 题面

Diameter 接口机升级后，计费网关反复收到同一笔在线计费的重复扣款，抓包里同一个端到端请求号被送进业务处理两次；同时部分对等体在看门狗超时后仍被继续投递请求，链路僵死数小时，值班同事按重复工单逐笔追账，仍然解释不了另一批请求为何落在已经可疑的链路上。问题集中在 gsb/batch53-go-safety-net-01 的 diameter_peer_arbiter.go，类型 DiameterPeerArbiter 需要按对等体生命周期重新实现，包名为 task，模块路径保持不变。

对外能力如下：NewDiameterPeerArbiter(ArbiterConfig) *DiameterPeerArbiter；RegisterPeer(name string, cfg PeerConfig) (PeerInfo, error)；BeginCapabilityExchange(name string, req CapabilityRequest) (PeerInfo, error)；AcceptCapabilities(name string, ans CapabilityAnswer) (PeerInfo, error)；SubmitRequest(name string, req Request) (SubmitOutcome, error)；DeliverAnswer(name string, ans Answer) (DeliveryOutcome, error)；ProcessWatchdog(name string, elapsed time.Duration) (WatchdogOutcome, error)；ClosePeer(name, reason string) error；InFlight(name string) (InFlightStat, error)；AnswerFor(name string, e2e uint32) (Answer, bool)；Snapshot() ([]byte, error) 与 Restore([]byte) error。

需要同时满足的边界：
1. 对等体只有协商完成才能承载请求，处于待协商、可疑、关闭状态时提交请求一律报错；请求的应用域必须在该对等体协商通过的应用列表内，未声明的域直接拒绝；
2. 能力协商携带的跳数与业务请求的跳数都不得超过配置上限，超限拒绝且不改动状态；
3. 协商应答结果码不是成功值时对等体回到关闭，之后可以重新发起协商；
4. 端到端请求号相同的请求只能执行一次，首次结论出来后重复提交直接复用该结论，不再计入在途；
5. 结论尚未产生时的重复提交只登记一次在途，不得重复占用额度；
6. 在途请求数达到上限时新请求被拒绝，已有在途不受影响；
7. 看门狗第一次超时把对等体置为可疑，第二次超时才关闭，可疑期间不承载新请求；
8. 关闭对等体会让全部在途请求失效，关闭后再次关闭报错；
9. 重复结论缓存条数有上限，满时淘汰最早一条，被淘汰的请求号再次出现按新请求处理；
10. 应答必须能对应到在途请求，找不到对应请求的应答报错；
11. 对等体重新建立会话后，同一个请求号按新会话处理，不能命中上一个会话的重复结论；
12. 原请求所在会话已经关闭后才到达的应答要丢弃并留下可查记录，不能凭空建立新会话。

硬约束：同一对等体上并发发起协商只能有一个成功，其余必须拿到明确的状态错误，最终状态唯一；并发提交同一请求号只允许一次真正执行。快照要能在进程重启后恢复对等体状态、在途请求和重复结论，快照超过配置字节数时报错，恢复损坏内容时报错且不破坏现有状态。在途、跳数、重复缓存和快照大小都是硬上限，超限只能拒绝，不能静默丢弃或扩容。

验收：go test ./... 的 15 条用例必须全过，测试不得改动、跳过或按固定输入写死；并发协商、并发重复提交与快照恢复自行验证；只做本地实现。

## 运行方式

在题目目录执行：

```bash
go build ./...
go vet ./...
go test ./...
```

测试只依赖 Go 1.23 标准库，不需要网络。

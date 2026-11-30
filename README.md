# batch53-go-safety-net-02

- 模块路径：`gsb/batch53-go-safety-net-02`
- 包名：`task`
- 实现文件：`amqp_channel_warden.go`
- 测试文件：`tests/test_amqp_channel_warden_test.go`（恰好 15 条用例）

## 题面

消息网关切到单连接多通道复用后，订单消息偶尔被下游判成报文损坏：内容头和内容体之间插进了别的通道的方法帧；通道关闭后号码立刻被新通道拿走，旧通道剩余的内容体落到新通道上；流量突增时部分内容被静默丢弃，订单和对账批次都对不上，上线窗口内已经回滚两次配置，问题仍能稳定复现。通道复用是本季度新引入的链路，旧版本没有这些问题。问题集中在 gsb/batch53-go-safety-net-02 的 amqp_channel_warden.go，类型 AmqpChannelWarden 需要重新实现，包名为 task，模块路径保持不变。

对外能力如下：NewAmqpChannelWarden(WardenConfig) *AmqpChannelWarden；OpenConnection(connID string) error；CloseConnection(connID, reason string) error；OpenChannel(connID string, channel uint16) (ChannelInfo, error)；CloseChannel(connID string, channel uint16) (CloseOutcome, error)；SendMethod(connID string, channel uint16, method Method) error；SendContent(connID string, channel uint16, content Content) (Sent, error)；SetFlow(connID string, channel uint16, credit int) (FlowState, error)；Heartbeat(connID string, elapsed time.Duration) (HeartbeatOutcome, error)；PendingFrames(connID string, channel uint16) int；DrainFrames(connID string) []Frame；Snapshot() ([]byte, error) 与 Restore([]byte) error。

需要同时满足的边界：
1. 同一通道的内容头与内容体必须连续发出，中间不得插入任何其他通道的方法帧或内容帧；
2. 通道号在关闭完成前不得复用，关闭未完成时用同号打开要报错；
3. 通道关闭完成后号码可以重新打开，重复关闭或关闭不存在的通道报错；
4. 方法帧、内容头、内容体分别计算单帧大小，超过配置上限一律拒绝，不截断也不入队；
5. 空内容头或空内容体视为非法内容，整体拒绝，不能只发一半；
6. 流控额度按字节整值覆盖，负数报错；额度不足时内容整体挂起而不是丢弃；
7. 挂起内容按到达顺序排队，额度恢复后按顺序放行，放行结果可以查询；
8. 挂起帧数达到上限后新内容直接拒绝，已有挂起不受影响；
9. 单连接通道数达到上限后不能继续开通道，已有通道不受影响；
10. 连接关闭后所有通道一起失效并拒绝新帧，重复关闭报错；
11. 心跳未超时不得影响通道，心跳超时后所有通道一起失效并保留可查询的关闭原因；
12. 通道关闭请求与在途内容体同时出现时，必须先排空或明确拒绝，不能出现半关闭状态。

硬约束：同一连接上并发开同一个通道号只能有一个赢家，输家拿到明确冲突；并发发送内容时每个通道的头体对必须保持原子，不能与其他通道交错。快照要恢复连接、通道、额度与挂起内容，快照超限报错，恢复损坏内容报错且不影响现有连接。通道数、单帧大小、挂起帧数与快照大小都是硬上限，超限只能拒绝或挂起，不能静默覆盖。

验收：go test ./... 的 15 条用例必须全过，测试不得改动、跳过或按固定输入写死；并发开通道、并发发送与快照恢复自行验证；只做本地实现。

## 运行方式

在题目目录执行：

```bash
go build ./...
go vet ./...
go test ./...
```

测试只依赖 Go 1.23 标准库，不需要网络。

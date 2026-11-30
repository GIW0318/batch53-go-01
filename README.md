# batch53-go-safety-net-04

- 模块路径：`gsb/batch53-go-safety-net-04`
- 包名：`task`
- 实现文件：`gtpu_tunnel_ledger.go`
- 测试文件：`tests/test_gtpu_tunnel_ledger_test.go`（恰好 15 条用例）

## 题面

核心网割接后，同一 TEID 的上下行报文被送到两条隧道，计费话单重复；对端重启后旧隧道仍被当成活隧道继续转发，回声探测超时后隧道又被直接删掉，正在承载的业务瞬间中断，值班人员只能靠抓包逐个猜。割接前同一套地址还能正常工作，割接后新旧记录混在一起，排查时连哪条是活的都分不清。问题集中在 gsb/batch53-go-safety-net-04 的 gtpu_tunnel_ledger.go，类型 GtpuTunnelLedger 需要重新实现，包名为 task，模块路径保持不变。

对外能力如下：NewGtpuTunnelLedger(LedgerConfig) *GtpuTunnelLedger；CreateTunnel(peer string, req TunnelRequest) (Tunnel, error)；Lookup(peer string, teid uint32) (Tunnel, bool)；UpdateRestartCounter(peer string, counter uint32) (RestartOutcome, error)；HandleEchoRequest(peer string, teid uint32, seq uint32) (EchoOutcome, error)；HandleEchoResponse(peer string, teid uint32, seq uint32) (EchoOutcome, error)；EchoTimeout(peer string, teid uint32, seq uint32) (EchoOutcome, error)；MarkStale(peer string, teid uint32) error；Reclaim(peer string, teid uint32) (Tunnel, error)；SweepStale(peer string) int；Tunnels(peer string) []Tunnel；Snapshot() ([]byte, error) 与 Restore([]byte) error。

需要同时满足的边界：
1. TEID 为零、peer 地址为空都视为非法，不能建立隧道；
2. TEID 在当前重启计数下同一 peer 唯一，重复建立报错；不同 peer 可以使用相同 TEID；旧计数留下的陈旧记录不参与唯一性判断；
3. 首次登记 peer 时以其重启计数作为基线，之后建立的隧道必须携带相同计数；
4. 重启计数只能严格递增，相等或回退一律报错且不改动任何隧道；
5. 重启计数变化后该 peer 的旧隧道立即失效，查询不到但仍保留在列表里等待回收；
6. 同一 TEID 在对端重启后被重新分配时，新旧隧道要按重启计数区分，不能互相覆盖；
7. 回声请求只能针对当前有效的隧道发起，同一隧道同时只能有一个待答序号；
8. 回声等待队列有上限，满时新探测直接拒绝；同一序号重复发起报错；
9. 回声应答必须匹配待答序号，不匹配只记未命中，不改变隧道状态；
10. 回声超时只把隧道置为可疑，不能删除仍在承载的隧道，可疑隧道仍然可以查询；
11. 回收与扫描回收只针对可疑或陈旧隧道，活跃隧道回收报错；陈旧隧道在回收前继续占用配额。
12. 回声应答在隧道回收之后才到达时只更新统计，不得复活隧道，也不得重建同名记录。

硬约束：同一 peer 并发建立同一 TEID 只能成功一个，其余拿到明确冲突，不能出现两条活记录；并发回收与查询要么看到完整旧状态，要么看到已回收。快照要恢复 peer 计数基线、隧道状态、待答序号与统计，快照超限报错，恢复损坏内容报错。隧道总数、单 peer 隧道数、回声队列和快照大小都是硬上限，超限只能拒绝，不能静默扩容。隧道配额与回声队列的占用和释放要对得上，回收之后必须真正归还容量。

验收：go test ./... 的 15 条用例必须全过，测试不得改动、跳过或按固定输入写死；并发建立、并发回收与快照恢复自行验证；只做本地实现。

## 运行方式

在题目目录执行：

```bash
go build ./...
go vet ./...
go test ./...
```

测试只依赖 Go 1.23 标准库，不需要网络。

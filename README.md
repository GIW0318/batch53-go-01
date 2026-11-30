# batch53-go-safety-net-03

- 模块路径：`gsb/batch53-go-safety-net-03`
- 包名：`task`
- 实现文件：`sftp_handle_warden.go`
- 测试文件：`tests/test_sftp_handle_warden_test.go`（恰好 15 条用例）

## 题面

运维平台接入 SFTP 批量取数后接连出现两类事故：文件句柄关闭后仍有读写请求落盘，把下游文件写花；窗口额度不足时部分读写被直接丢掉，对账批次缺行却没有任何报错，财务只能人工翻日志，换回旧客户端后事故消失，但新客户端已经无法回退。批处理高峰期每秒数百次读写，任何一处丢请求都会放大成整批失败。问题集中在 gsb/batch53-go-safety-net-03 的 sftp_handle_warden.go，类型 SftpHandleWarden 需要重新实现，包名为 task，模块路径保持不变。

对外能力如下：NewSftpHandleWarden(SessionConfig) *SftpHandleWarden；OpenSession(sessionID string) (SessionInfo, error)；CloseSession(sessionID, reason string) error；OpenHandle(sessionID, path string, flags HandleFlags) (HandleInfo, error)；ReadAt(sessionID, handle string, offset int64, length int) (ReadResult, error)；WriteAt(sessionID, handle string, offset int64, data []byte) (WriteResult, error)；CloseHandle(sessionID, handle string) error；Window(sessionID string) (WindowState, error)；AckRequests(sessionID string, count int) (WindowState, error)；PollCompletions(sessionID string) []Completion；Snapshot() ([]byte, error) 与 Restore([]byte) error。

需要同时满足的边界：
1. 会话未建立或已断开时，所有句柄、读写和窗口操作一律报错；
2. 句柄必须明确声明读或写，两者都不声明报错；读句柄不能写，写句柄不能读；
3. 单会话句柄数达到上限后新开句柄拒绝，已有句柄不受影响；
4. 句柄关闭后读写一律报错，重复关闭也报错；
5. 写偏移超过当前文件末尾一律拒绝，不允许空洞补零；偏移等于末尾表示追加；
6. 读起点达到或超过文件末尾报错，读长度越过末尾时返回实际可用字节并标记截断，不得静默补齐；单次读写长度超限拒绝，负偏移与零长度视为非法输入；
7. 同一句柄并发写同一偏移必须串行化，后到者拿到明确冲突而不是覆盖，不能出现两次写都成功；
8. 窗口额度按字节计，单次请求大于窗口总容量时直接拒绝，不做排队；
9. 窗口剩余额度不足时请求整体挂起而不是丢弃，挂起请求按到达顺序排队；
10. 应答释放额度后按顺序放行挂起请求，放行结果通过完成列表返回，释放数量超过在途数量报错；
11. 同一会话在途请求数达到上限时新请求直接拒绝，不能借排队绕过；
12. 会话断开时未完成的请求要统一失败并保留原因，不能留下永远查不到结果的黑洞。

硬约束：句柄内容、窗口记账与冲突判定必须在同一把锁的保护下推进；并发关闭与读写只能得到确定结果，不能读出半份数据。快照要恢复会话、句柄内容、在途额度与挂起请求，快照超限报错，恢复损坏内容报错。句柄数、在途数、窗口字节、单次长度和快照大小都是硬上限，超限只能拒绝或排队。窗口与完成列表的记账必须能对上每一个字节和每一条请求，不允许凭估算放行。

验收：go test ./... 的 15 条用例必须全过，测试不得改动、跳过或按固定输入写死；并发读写、窗口排队与快照恢复自行验证；只做本地实现。

## 运行方式

在题目目录执行：

```bash
go build ./...
go vet ./...
go test ./...
```

测试只依赖 Go 1.23 标准库，不需要网络。

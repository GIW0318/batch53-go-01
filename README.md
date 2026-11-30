# batch53-go-app-server2-02 / group_commit_coordinator

模块路径：`gsb/batch53-go-app-server2-02`
包名：`task`
实现文件：`group_commit_coordinator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-app-server2-02` 导入实现）

## 题面

凌晨的账单导入任务上线后，写入链路接连出现三种异常：一部分客户端已经收到成功回执，重放日志里却找不到对应记录；同一时刻提交的两批写入，后一批先被确认，前一批的等待者迟迟不返回；还有一次磁盘写失败，界面显示整批失败，但其中几条已经被下游读到。排查发现组提交把批次边界、落盘位点与确认顺序混在了一起，取消和确认也没有共同的时间基准。问题落在模块 gsb/batch53-go-app-server2-02 的 group_commit_coordinator.go，包名为 task，需要把 GroupCommitCoordinator 修好，让每个等待者都能追溯到所属批次与落盘位点。

对外接口保持：
NewGroupCommitCoordinator(cfg CoordinatorConfig) *GroupCommitCoordinator
Submit(req CommitRequest) (CommitWaiter, error)
Flush() (CommitResult, error)
Commit(batchID uint64) (CommitResult, error)
Fail(batchID uint64, reason string) error
Ack(position uint64) ([]string, error)
Cancel(id string) error
Stats() CommitStats
Batch(batchID uint64) (BatchInfo, bool)
Waiter(id string) (CommitWaiter, bool)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要守住的行为与边界：
1. 等待者编号为空、大小为非正数、单条超过上限都拒绝，分别返回 ErrInvalidWaiter、ErrInvalidSize、ErrItemTooLarge；重复的存活编号返回 ErrDuplicateWaiter。
2. 等待者总数、单批条数、单批字节数、同时打开的批次数都是硬上限，超限拒绝新请求，已入批的等待者不受影响。
3. 批次在条数到顶或字节装不下下一个请求时封批；单条请求超过单批字节预算但未超过单条上限时单独成批，不与同批的小请求混在一起。
4. 提交必须按批次先后进行，跳过前面的已封批次或重复提交同一批次返回 ErrOutOfOrder；未知批次返回 ErrBatchNotFound，未封批的批次提交返回 ErrBatchSealed。
5. 每次成功提交分配一个递增的落盘位点，批次内全部等待者共享该位点，位点在快照与恢复后不得回退。
6. 确认严格按位点推进：位点必须大于上次确认且不超过最后落盘位点，否则返回 ErrOutOfOrder；同一位点内的等待者按入队顺序返回。
7. 落盘失败时整批回滚：该批等待者全部作废并可重新提交，批次标记失败，失败批次数递增，不允许只回滚其中一部分。
8. 已落盘但尚未确认的批次不允许再判失败，返回 ErrAlreadyDurable；已经确认过的批次再次判失败返回 ErrAlreadyAcked。
9. 取消只对尚未封批的等待者生效，取消后不再占用批次名额与等待者名额；对不存在或已离开等待队列的编号返回 ErrUnknownWaiter。
10. 统计要如实给出提交数、封批数、落盘批次数、失败批次数、已确认等待者数、最后位点、在途等待者与打开批次数。
11. 快照保存未完成批次、在途等待者与已落盘位点；恢复后位点继续递增，未完成批次仍可提交，已落盘但未确认的等待者按位点补确认而不重复写入。
12. 快照损坏返回 ErrBadSnapshot，不得清空现有状态。

硬约束：提交、封批、确认、取消与失败判定共用同一临界区，并发下不得出现位点回退或同一等待者被确认两次；落盘与确认必须分开记账，确认只发生在整批落盘成功之后；等待者数、批大小与打开批次数都是硬边界，超限拒绝而不是覆盖或裁剪。

验收：go test ./... 跑出 15 条用例全绿；不许改测试、跳过或按固定输入写死；并发提交与重启恢复自行验证；只做本地实现。

## 运行方式

```bash
go test ./...
```

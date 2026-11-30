# batch53-go-sys-virt2-04 / blob_fetch_scheduler

模块路径：`gsb/batch53-go-sys-virt2-04`
包名：`task`
实现文件：`blob_fetch_scheduler.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-sys-virt2-04` 导入实现）

## 题面

镜像仓库切到多副本拉取之后，值班遇到一串互相牵连的问题。同一个基础层被三个镜像引用，三份任务各自把同一段数据下载了一遍，暂存目录里出现三份同名 blob；其中一次校验发现摘要对不上，清理脚本把整个镜像已经校验通过的其它层一起删了，重拉又花了二十分钟；还有人取消了自己不再需要的拉取，结果同一摘要上另一个服务的下载被一起停掉，那个服务启动时直接报层缺失；磁盘告警之后，新任务继续写入，把本来就紧张的暂存空间挤到零，已经下好的片段也被清掉。问题落在模块 gsb/batch53-go-sys-virt2-04 的 blob_fetch_scheduler.go，包名 task，类型 BlobFetchScheduler，现有方法都还没有实现。

公开接口保持如下：
NewBlobFetchScheduler(opts SchedulerOptions) *BlobFetchScheduler
Enqueue(digest string, size int64, owner string) (BlobTask, error)
Start(digest string) (BlobTask, error)
WriteChunk(digest string, offset int64, data []byte) error
Verify(digest string, sum string) (BlobTask, error)
Cancel(digest, owner string) (BlobTask, error)
Task(digest string) (BlobTask, bool)
SetDiskFree(bytes int64)
Stats() SchedulerStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 摘要必须是六十四位十六进制串，否则 Enqueue 返回 ErrInvalidDigest；使用者为空白返回 ErrInvalidOwner。
2. 大小必须为正且不超过 MaxBlobSize，否则分别返回 ErrInvalidSize 与 ErrBlobTooLarge；被拒绝的请求不得留下任务。
3. 新任务入队状态为 queued，等待者计一，版本从 1 起，Stats 的排队计数加一；同一摘要重复入队只增加等待者，不新建任务；Task 按摘要查询，未知摘要返回 false。
4. Start 把 queued 置为 active 并让版本加一，Stats 里的排队与下载中计数随之变化；已处于 active 时再次 Start 幂等返回当前任务，不重复计数；未知摘要返回 ErrTaskNotFound。
5. 同时处于 active 的任务数达到 MaxActive 时，Start 返回 ErrTooManyActive 且任务保持 queued，不得挤掉已在下载的任务。
6. 只有 active 任务接受写入，否则返回 ErrTaskNotActive；偏移为负或越过任务大小返回 ErrOffsetOutOfRange；片段可以乱序写入，Written 与 Stats 的累计写入字节按已覆盖字节增加。
7. 暂存字节超过 StagingLimit 时拒绝本次写入并返回 ErrStagingLimit，已写入的片段保留，Stats 的暂存字节与 Written 保持一致。
8. 覆盖不足时 Verify 返回 ErrIncomplete 且不改变任务状态；覆盖完整且摘要一致时置为 verified，Verified 记满，暂存字节释放，Stats 里的已校验计数加一。
9. 摘要不一致时整块作废并回到 queued，Written 归零，返回 ErrDigestMismatch，只影响这一个 blob。
10. Cancel 只移除调用者这个等待者；仍有等待者时任务继续，最后一个等待者取消才置为 cancelled，Stats 的已取消计数加一；非等待者取消返回 ErrNotWaiter。
11. 快照保存任务状态、已写偏移、等待者与版本，恢复后从最后完成校验的位置继续；载荷损坏返回 ErrBadSnapshot 且不破坏当前任务。
12. 磁盘空闲不足时 Start 让任务保持 queued 并返回 ErrDiskQuota，不得删除已经写入但未校验的片段。

硬性约束：同一摘要全局只存在一个任务，多个使用者共享同一份下载结果，不得重复占用暂存字节；写入、校验与取消按任务版本判定，版本只增不减；并发任务数、单 blob 大小、暂存字节与磁盘配额都是硬上限；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；摘要去重、配额暂停与重启续传请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```

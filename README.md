# batch53-go-infra-sre2-01 / log_tail_checkpoint

模块路径：`gsb/batch53-go-infra-sre2-01`
包名：`task`
实现文件：`log_tail_checkpoint.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-sre2-01` 导入实现）

## 题面

凌晨两点，值班同学发现订单服务的日志采集停在了三天前：文件被日志轮转改名以后，采集器仍然对着旧文件读，新文件一行都没进来；另一台机器上运维手工清空了大日志，采集器却从原偏移继续读，前半段内容永远丢了；还有一台机器重启后把已经上报过的两个小时日志又灌了一遍，下游对账出现重复单据。问题定位在模块 gsb/batch53-go-infra-sre2-01 的 log_tail_checkpoint.go，包名 task，类型 LogTailCheckpoint，请修好这套文件身份与断点账本。

关键方法签名保持如下：

NewLogTailCheckpoint(cfg TailConfig) *LogTailCheckpoint
Discover(path string) (FileHandle, error)
ReadBatch(handle string) (Batch, error)
Commit(batchID string) error
Reopen(handle string) (FileHandle, error)
Pending(handle string) (int64, error)
Close(handle string) error
Stats() TailStats
Handles() []FileHandle
Snapshot() ([]byte, error)
Restore(data []byte) error

文件身份由设备号、inode 与文件头指纹共同确定，偏移只有在批次刷写成功后才提交。需要修好的行为：

1. 只上报以换行结束的完整行，记录里给出该行的起始偏移与含换行的字节长度；末尾没有换行的残行保留在待读区，等后续写入补齐后再上报。
2. 单批返回的字节数不得超过配置上限；单行本身超过上限时返回 ErrLineTooLong，且不得吞掉该行、不得推进读位置。
3. 已提交偏移只在 Commit 成功后推进；未提交的批次在 Reopen 后仍能按原起点重读。
4. 同一批次重复提交按幂等处理，返回成功且偏移只推进一次；未知批次返回 ErrUnknownBatch。
5. 文件被轮转后身份变化，按新身份从头读取，旧身份的偏移不得套到新文件上。
6. 同一 inode 上文件头指纹变化视为截断，已提交偏移归零并从头重读。
7. 同时打开文件数达到上限时，新的发现请求返回 ErrTooManyFiles；Close 释放一个名额后可以继续发现。
8. 读取、提交与轮转可以并发，偏移与待读字节的更新必须原子，任何时刻都不得看到只推进了一半的账本。
9. 重启恢复后从已提交偏移继续，未提交的数据可以重读；快照损坏返回 ErrBadSnapshot 且不破坏当前账本。
10. 去重窗口容量固定，同一文件身份、同一行偏移在窗口内只上报一次；窗口写满后淘汰最旧条目，被淘汰的偏移再次出现时按重复上报，绝不能因为窗口满而静默丢掉新行。
11. inode 被新文件复用时，必须靠文件头指纹区分，不能沿用旧文件的偏移。
12. 文件在读取过程中被删除但句柄仍然有效时，先把剩余内容读完再关闭句柄。

其中第 10 条只约束同一文件身份被重新发现时出现的重复行，同一句柄因未提交而重读不受该窗口限制。

硬性约束：同一句柄的读取与提交必须串行可见，多个句柄的并发提交不能互相覆盖已提交偏移；快照必须原子读出，恢复要么全成要么全不成，进程重启后文件身份、已提交偏移与去重窗口都要能续上；打开文件数、去重窗口条数、单批字节数都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发提交与重启续采请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径为 `gsb/batch53-go-infra-sre2-01`，根包 `task`，用例位于 `tests/`。

# batch53-go-data-crawl-05 / drop_folder_intake

模块路径：`gsb/batch53-go-data-crawl-05`
包名：`task`
实现文件：`drop_folder_intake.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-data-crawl-05` 导入实现）

## 题面

财务共享中心把票据从人工上传改成投放目录后，入库口连续出问题：扫描任务在文件刚创建时就把它准入，解析到一半发现内容截断；同一份报表被业务方复制到两个子目录，按内容去重没有生效，下游对账出现两份；月初文件量上来，配额被打满，值班同学为了腾空间删掉了一个已经准入的批次，结果处理中的任务整批失败。问题落在模块 gsb/batch53-go-data-crawl-05 的 drop_folder_intake.go，包名 task，类型 DropFolderIntake：文件要先经历大小与修改时间稳定的观察窗口，临时后缀与占用中的文件不进入准入，重名按内容摘要与来源路径判重，准入后移入处理区，完成或失败后归档或退回。

关键方法签名保持如下：

NewDropFolderIntake(cfg IntakeConfig) *DropFolderIntake
SetNow(now time.Time)
Scan(dir string, files []FileObservation) (ScanResult, error)
Stabilize(path string) (FileState, error)
Admit(path string) (FileState, error)
Dedup(path, digest string) (DedupResult, error)
Archive(path string) (FileState, error)
Reject(path, reason string) (FileState, error)
Quota() (QuotaState, error)
Query(path string) (FileState, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 目录为空白返回 ErrInvalidDir；文件路径含越界片段或不在该目录下返回 ErrPathEscape；目录数达到上限返回 ErrDirLimit。
2. 单次扫描文件数超过上限返回 ErrBatchLimit，整批拒绝，不得只记录前一部分。
3. 首次观察记录大小、修改时间、首次与最近看到时刻，状态为已观察。
4. 稳定要求大小与修改时间连续一个完整观察窗口不变；窗口内任何变化都重置起点，未满窗口的准入返回 ErrUnstableFile。
5. 临时后缀文件即使大小稳定也不得准入，必须等重命名完成；占用中的文件按未稳定处理。
6. 准入只接受已稳定文件；重复准入、已归档或已判重的文件再准入返回 ErrDuplicateAdmit；未跟踪路径返回 ErrFileNotFound。
7. 配额按已准入文件的字节数累计，归档或退回后释放；准入后配额不足返回 ErrQuotaExceeded，已准入批次不受影响。
8. 摘要为空返回 ErrEmptyDigest；同一路径先后给出不同摘要返回 ErrDigestConflict，原摘要保持不变。
9. 内容摘要相同但来源路径不同的文件只保留一份，另一份记录为重复并归档，不得让两份同时进入处理区。
10. 配额不足时按文件到达顺序拒绝新文件，不删除、不回退已经准入的批次；重试次数达到上限后不得继续自动重试。
11. 归档只接受已准入文件，成功后记录归档位置并释放配额；退回必须带原因，空白原因返回 ErrReasonRequired，退回同样释放配额并记录原因。
12. 快照保留已见摘要、稳定观察、配额与归档位置；载荷损坏返回 ErrBadSnapshot 且不得破坏当前状态；恢复后不得把已归档文件重新准入，配额也不得回落到未记录的状态。

硬性约束：扫描、稳定判定、准入与归档必须原子，并发扫描与准入不得让同一摘要进入两条处理线路，也不得让配额被突破；快照必须原子读取，恢复要么全成要么全不成，重启后摘要索引、稳定观察与配额不得丢失；目录数、单批文件数、稳定窗口、配额字节与重试次数都是硬限制。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发准入与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

# batch53-go-infra-cloud2-05 / quota_borrow_ledger

模块路径：`gsb/batch53-go-infra-cloud2-05`
包名：`task`
实现文件：`quota_borrow_ledger.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-cloud2-05` 导入实现）

## 题面

共享配额池上线后，两个命名空间各自的用量都没到上限，池子却先被借空，排在后面的任务全部失败；有团队把同一条借用在重试逻辑里归还了两次，可用量凭空翻倍；回收任务又只按当前用量排序，把刚借出、优先级更高的任务先回收掉，值班同学只能手工补额度。问题落在模块 gsb/batch53-go-infra-cloud2-05 的 quota_borrow_ledger.go，包名为 task，类型 QuotaBorrowLedger，测试经 gsb/batch53-go-infra-cloud2-05 导入。

关键方法签名保持如下：

NewQuotaBorrowLedger(cfg LedgerConfig) *QuotaBorrowLedger
SetSharedPool(total Resource) error
SharedPool() Resource
SetQuota(namespace string, quota Resource) error
Quota(namespace string) (Resource, bool)
Borrow(namespace string, request Resource, priority int) (Lease, error)
Return(leaseID string) error
Available(namespace string) (Resource, error)
Reclaim(priority int) ([]string, error)
Lease(leaseID string) (Lease, bool)
Leases() []Lease
Usage(namespace string) (Usage, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 资源量任一维度为负返回 ErrInvalidResource；共享池下调到低于已借出总量返回 ErrPoolTooLow，已生效借用不受影响。
2. 命名空间为空白返回 ErrInvalidNamespace；配额任一维度为负返回 ErrInvalidResource；命名空间数超过上限返回 ErrNamespaceLimit。
3. 配额下调到低于该命名空间已借出量返回 ErrQuotaTooLow，已有借用保持有效，可用量不得出现负值。
4. Borrow 同时检查共享池余量与借用方剩余额度，两项都满足才扣减；任一项不足返回 ErrQuotaExceeded，不得只扣一半或留下半条借用。
5. 请求量为零、任一维度为负返回 ErrInvalidResource；优先级为负或超过档位上限返回 ErrPriorityRange；未知命名空间返回 ErrNamespaceUnknown。
6. 借用成功返回带标识、命名空间、资源量、优先级、创建序与有效标记的租约；租约标识单调生成，创建序用于同优先级排序。
7. 同一命名空间的借用串行判定，并发请求不得超卖该命名空间额度；不同命名空间的判定不互相阻塞。
8. Return 释放整条借用并把额度还回共享池与命名空间；未知租约返回 ErrLeaseNotFound，已失效租约再次归还不重复释放额度。
9. Reclaim 回收优先级不高于给定档位的有效借用，按优先级从低到高、同优先级按创建序从早到晚处理，被回收的租约标记失效并释放额度，返回按处理顺序排列的标识。
10. Available 取命名空间剩余额度与共享池余量在每个维度上的较小值；Usage 给出配额、已借与可用三项。
11. 快照保存共享池、各命名空间配额、租约与创建序水位；恢复后未归还的租约继续有效，载荷损坏返回 ErrBadSnapshot 且不破坏当前台账。

硬性约束：共享池与命名空间额度的扣减必须在同一临界区完成，失败不得留下部分扣减；同一命名空间的借用按请求顺序判定，不同命名空间之间不互相阻塞；快照必须原子读取，恢复要么全成要么全不成，重启后未归还租约继续生效并占用额度；共享池总量、命名空间数、租约数与优先级档位都是硬上限。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发借用与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

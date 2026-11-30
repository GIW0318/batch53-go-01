# batch53-go-sys-virt-02 / virtiofs_cache_coordinator

模块路径：`gsb/batch53-go-sys-virt-02`
包名：`task`
实现文件：`virtiofs_cache_coordinator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-sys-virt-02` 导入实现）

## 题面

共享文件系统客户端升级后的第一周，设计团队连续报障：宿主侧删除了一个文件，客户端仍能按旧缓存打开内容；一次目录批量替换后，失效通知乱序到达，客户端把已经提升的代际又降了回去，后续读到的目录项一半新一半旧；缓存压力上来时，正在被读的条目被容量淘汰当场消失，读请求直接失败；另一台机器上的 inode 被复用后，新文件命中了旧代际的缓存。排查发现，条目、代际、失效通知队列与租约各自为政，客户端把收到通知当成了必须应用。问题落在模块 gsb/batch53-go-sys-virt-02 的 virtiofs_cache_coordinator.go，包名为 task，类型 VirtiofsCacheCoordinator，测试经 gsb/batch53-go-sys-virt-02 导入。

关键方法签名保持如下：

NewVirtiofsCacheCoordinator(cfg CacheConfig) (*VirtiofsCacheCoordinator, error)
CreateEntry(inode, parent int, name string) (CacheEntry, error)
Lookup(inode, generation int) (CacheEntry, bool)
Entry(inode int) (CacheEntry, bool)
AcquireLease(inode int) (Lease, error)
ReleaseLease(leaseID string) error
NoteHostChange(inode int) (int, error)
DeliverInvalidation(inode, generation int) (Invalidation, error)
ApplyInvalidations(inode int) (InvalidationResult, error)
EvictToSize(target int) ([]int, error)
Stats() CacheStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 每个 inode 首次建立缓存时代际为一；inode 与目录名必须有效，同一 inode 已有有效或陈旧条目时重复建立按幂等返回原条目，不额外占用容量。
2. 只有条目有效且代际与请求一致时才命中；陈旧、失效中、已失效的条目一律不命中，调用方必须重新获取内容。
3. 宿主侧变更必须先提升条目代际，再投递对应代际的失效；投递代际不得高于条目当前代际，未知 inode 或非法代际直接拒绝。
4. 旧代际的失效通知到达时不回退本地代际，直接丢弃；同一 inode 的失效只让最高代际生效，重复通知只生效一次。
5. 持有效租约的条目不能被容量淘汰，租约释放后才成为淘汰候选；只有有效条目可以取得新租约，租约总数有上限，超限拒绝新的租约。
6. inode 被复用时必须使用新的代际，旧代际的条目不得命中；代际历史在条目被淘汰或删除后仍要保留。
7. 条目数、单目录条目数和失效队列长度都有上限，达到上限时拒绝新的缓存请求并保留现有条目，不得为了接纳新条目淘汰有效条目。
8. 容量淘汰按先已失效、再陈旧、后有效的顺序进行，同状态按建立先后；持租约的条目跳过，目标容量无法达成时返回错误并保留未被淘汰的条目。
9. 失效应用后条目进入已失效，再次读取必须重新建立；已失效条目不得因为恢复或重复通知而复活。
10. 快照要包含条目、代际、租约和失效队列，恢复后代际不得回退；载荷损坏返回错误且不得破坏当前缓存。
11. 失效通知的编号必须唯一，应用后状态为已应用，被丢弃的记为已丢弃；队列计数只统计尚未应用的条目。
12. 查询、建立、租约取得与失效应用必须在同一临界区完成，并发的宿主变更与失效应用不得让代际回退，也不得让同一通知生效两次。

硬性约束：条目数、单目录条目数、失效队列与租约数是硬上限，任何入口不得越过；代际只能单调递增，旧通知只能丢弃不能回退；快照必须原子读取，恢复失败不得破坏当前缓存。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发失效与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

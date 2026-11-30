# batch53-go-game-dev2-05 / entity_id_allocator

模块路径：`gsb/batch53-go-game-dev2-05`
包名：`task`
实现文件：`entity_id_allocator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-dev2-05` 导入实现）

## 题面

跨服战场合服后，客户端陆续报告看见不存在的实体：有的编号指向已经销毁的单位，有的两个新实体共用一个编号，旧引用还能命中新单位并被当成友军。运维复盘发现合服时容量被临时调小，预留中的号段和已提交编号混在一起，回滚脚本又把空闲表覆盖成另一份。问题集中在模块 gsb/batch53-go-game-dev2-05 的 entity_id_allocator.go，包名 task，类型 EntityIDAllocator，这属于缺陷修复。

关键方法签名保持如下：
NewEntityIDAllocator(capacity int) *EntityIDAllocator
SetNow(now time.Time)
Allocate(kind, owner string) (EntityRef, error)
AllocateBatch(kind string, n int) ([]EntityRef, error)
Commit(refs []EntityRef) error
Release(ref EntityRef) error
Reserve(kind string, n int, ttl time.Duration) (Reservation, error)
ReservationCommit(res Reservation) ([]EntityRef, error)
ReservationCancel(res Reservation) error
Lookup(id uint32) (EntityRef, bool)
Validate(ref EntityRef) bool
SetCapacity(limit int) error
Stats() IDStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 种类或归属为空白时分配分别返回 ErrInvalidKind 与 ErrInvalidOwner；编号空间用尽返回 ErrIDSpaceExhausted，不得回绕覆盖仍在使用的槽位。分配从编号最小的空闲槽位开始，批量分配按槽位升序返回。
2. Allocate 立即生效，返回的引用可被 Validate 认可、可被 Lookup 查到；同一槽位重新分配时代际必须递增，旧代际引用一律失效。
3. Release 只接受当前代际且已生效的引用，重复释放或代际不符返回 ErrRefInvalid，不存在的槽位返回 ErrSlotNotFound，被拒绝的释放不改动统计。
4. AllocateBatch 返回待提交批次，提交前 Validate 为假、Lookup 查不到且计入待提交数；Commit 之后整批生效；同一批重复 Commit 按幂等成功处理。
5. Commit 中任一引用无效时整批不生效并返回 ErrRefInvalid，已生效记录保持原样。
6. 批量分配在容量不足时整批失败，不占用任何槽位，后续单笔分配仍可正常进行。
7. Reserve 预留号段并计入预留数，预留期间这些槽位不能被普通分配使用；预留数量非正返回 ErrInvalidCount，存活期非正返回 ErrInvalidTTL，种类为空返回 ErrInvalidKind。
8. ReservationCommit 把预留转成正式引用并清空预留数，已经取消或不存在返回 ErrReservationNotFound。
9. ReservationCancel 整批归还预留槽位，重复取消返回 ErrReservationNotFound，归还后槽位可被重新分配。
10. 容量下调只作用于空闲且未预留的槽位，已分配与已预留的保留到释放；空闲数只统计容量范围内且空闲未预留的槽位，下调后没有可用槽位时新分配返回 ErrIDSpaceExhausted；容量非正返回 ErrInvalidCapacity 且原容量不变。
11. 快照保存容量、空闲表、代际水位与预留；恢复后旧引用不能误伤新实体，容量与代际以快照为准，载荷损坏返回 ErrBadSnapshot 且不改动现有分配表。
12. 代际回绕到零时，客户端缓存的旧引用必须判为失效，而不是与新一代实体重合；容量下调后已预留但未提交的号段仍可提交，超出新上限的部分在提交时整批拒绝；批量分配中任一槽位校验失败时整批不生效，不留下半批已提交编号。

硬性约束：分配、提交与释放按槽位分段加锁，并发分配不得把同一槽位发给两个实体，并发释放不得把代际水位写回旧值；预留数不得超过容量本身；快照原子读取，恢复要么全成要么全不成；容量与编号空间都是硬边界，超出只能拒绝。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发分配与重启恢复请自行构造场景核验，只做本地实现，测试经 gsb/batch53-go-game-dev2-05 导入实现。

## 运行方式

在包目录执行：

```bash
go build ./...
go vet ./...
gofmt -l .
go test ./... -count=1
```

题目要求 `go test ./...` 的十五个用例全部通过；不要修改 `tests/` 下的用例、不要跳过、不要按固定输入写死结果。

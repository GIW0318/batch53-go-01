# batch53-go-infra-cloud-03 / ipam_pool_allocator

模块路径：`gsb/batch53-go-infra-cloud-03`
包名：`task`
实现文件：`ipam_pool_allocator.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-cloud-03` 导入实现）

## 题面

双栈集群扩容那天，平台一次性申请同组 IPv4 与 IPv6 网段：IPv6 池先分配成功，IPv4 池随后不足，结果一半网段挂在账上没人用，另一半租户拿不到；同一块网段被两个脚本先后释放，第二次释放又把隔离期重置了一遍；碎片整理脚本跑完后，几条已委派的网段被搬到了别的前缀，租户侧的路由直接失效。问题落在模块 gsb/batch53-go-infra-cloud-03 的 ipam_pool_allocator.go，包名为 task，类型 IpamPoolAllocator，测试经 gsb/batch53-go-infra-cloud-03 导入。

关键方法签名保持如下：

NewIpamPoolAllocator(cfg AllocatorConfig) *IpamPoolAllocator
SetNow(now time.Time)
CreatePool(spec PoolSpec) error
Delegate(pool, tenant, family string) (Delegation, error)
DelegateDualStack(pool, tenant string) (Delegation, error)
Release(delegationID string) (ReleaseResult, error)
FreeBlocks(pool, family string) ([]Block, error)
Reserve(pool, family, cidr string) (Reservation, error)
ReleaseReservation(pool, id string) error
SweepQuarantine() (int, error)
Defragment(pool string) (int, error)
Blocks(pool, family string) ([]Block, error)
PoolStatus(pool string) (PoolStatus, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 池名为空白、两个地址族都未给出、CIDR 语法错误、块前缀短于池前缀或超过地址族位数时，建池整单被拒绝，分别返回 ErrInvalidPool、ErrInvalidCIDR 与 ErrInvalidPrefix，不留下半个池。
2. 池名全局唯一，重复建池返回 ErrPoolExists，原池的块、委派与预留不变。
3. 建池时按给定块前缀把每个地址族的父网段切成等长整块，块数超过配置上限时整池拒绝并返回 ErrLimitExceeded。
4. 委派按整块发放，不按单个地址拆分；请求的地址族不在池内或族名非法时返回 ErrInvalidFamily，池不存在返回 ErrPoolNotFound。
5. 空闲块全被占用、预留或隔离时委派返回 ErrNoFreeBlock，同一块不会同时发给两个租户。
6. 双栈委派必须同时拿到同组一个 IPv4 块与一个 IPv6 块；任一地址族不足时整单失败，另一族不得留下占位或半条委派记录。
7. 释放先进入隔离队列，隔离期从释放时刻起算，期满后由清理动作放回空闲；同一块重复释放返回首次结果，不重复进入隔离，也不延长隔离期；隔离中的块在到期前不能被重新委派；隔离队列达到上限时拒绝新的释放并保留现有委派。
8. 委派出去的块不能与任何其它委派或预留区段重叠；对已委派块或其覆盖范围做预留返回 ErrOverlap；被预留的块不参与委派。
9. 预留区段必须落在池的地址族范围内且按整块对齐，重复预留同一块返回 ErrOverlap，不产生第二条预留记录。
10. 碎片整理只允许移动空闲块，已委派、隔离中与预留中的块不得搬迁；整理不改变任何已委派网段，返回移动过的空闲块数量。
11. 快照包含池结构、块状态、委派、隔离队列与预留；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态，恢复后已委派的块不能被再次委派，已释放但未到期的块仍处于隔离中。

硬性约束：委派与释放在池级别串行判定，跨池不共享块，并发委派不得把同一块发给两个租户；快照必须原子读取，恢复要么全成要么全不成，重启后委派与隔离状态不得丢失；池容量、单池块数、隔离队列长度与预留区段数都是硬上限：划分超限整池拒绝，隔离满时拒绝新的释放，预留满时拒绝新的预留，并保留现有委派。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发委派、隔离到期与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
cd batch53-go-infra-cloud-03
go test ./...
```

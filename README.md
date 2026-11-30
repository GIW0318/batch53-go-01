# batch53-go-infra-sre-04 / connection_pool_governor

模块路径：`gsb/batch53-go-infra-sre-04`
包名：`task`
实现文件：`connection_pool_governor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-sre-04` 导入实现）

## 题面

大促前夜，订单库的连接池开始出现两类怪事：有的租户一次批量任务就把池子借空，隔壁租户明明排在最前面却一直拿不到连接；运维为了止血把池上限从二百调到八十，正在跑的借出连接被一起清掉，长事务直接报连接关闭；有人把校验没通过的连接还回空闲队列，下一个租户拿到就复用失败的事务；排空窗口里新请求还在建连，旧连接归还后又被借出去，池子始终排不空。复盘发现，借出、归还、校验、空闲回收和等待队列各写各的，租户配额与池上限调整也没有顺序约束。问题落在模块 gsb/batch53-go-infra-sre-04 的 connection_pool_governor.go，包名为 task，类型 ConnectionPoolGovernor，测试经 gsb/batch53-go-infra-sre-04 导入。

关键方法签名保持如下：

NewConnectionPoolGovernor(cfg PoolConfig) *ConnectionPoolGovernor
SetNow(now time.Time)
Acquire(tenant string) (Lease, error)
Reserve(tenant string) (Ticket, error)
Release(leaseID int, healthy bool) (Grant, error)
Discard(leaseID int) error
Validate(connID int) error
SetMaxSize(n int) error
SetTenantQuota(tenant string, n int) error
WaitQueue() []Ticket
ReclaimIdle(limit int) (int, error)
Drain() error
Idle() []Connection
Stats() Stats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 获取前校验租户：名称空白返回 ErrInvalidTenant，未登记配额返回 ErrTenantUnknown，同时借出数达到配额返回 ErrTenantQuotaExceeded；其他租户不受影响。
2. 池容量：有空闲先复用，没有空闲且总数未达上限才新建；达到上限返回 ErrPoolExhausted，不得无限建连。
3. 归还：借出标识不存在返回 ErrLeaseNotFound；健康连接在未排空且未超过最大存活时间时回到空闲队列，可被再次借出。
4. 校验不通过的连接直接关闭，不放回空闲队列，也不得被下一个租户拿到。
5. 超过最大存活时间的连接在归还时关闭，正在借出的连接不被强制中断，也不因超龄提前报错。
6. 等待队列先来先服务：归还释放出的连接交给队首中配额允许的请求；暂时超配额的租户跳过但保留位置，其他租户不得插到它前面。
7. 排队上限：达到上限后新的等待请求返回 ErrWaitQueueFull，队列已有请求不受影响。
8. 下调池上限只回收空闲连接，按最久未使用优先关闭，已借出连接不清退，归还时仍超出新上限的连接直接关闭；新上限立即阻止继续新建，上限非正返回 ErrInvalidMaxSize。
9. 设置池上限推进连接代际，新连接使用当前代际；代际只增不减，查询能读到当前值。
10. 排空：停止授予新连接，排空期间新获取返回 ErrPoolDraining 且不建立新连接；重复排空返回 ErrDrainInProgress；已借出连接归还后关闭，全部归还后回到非排空。
11. 空闲回收接口按最久未使用优先关闭，参数为负返回 ErrInvalidLimit；实际关闭数量如实返回。
12. 快照包含池配置、租户配额与空闲连接清单；恢复后空闲连接可以复用、配额仍然生效，已关闭连接不得回到空闲队列，载荷损坏返回 ErrBadSnapshot。

硬性约束：同一连接同一时间只能被一个调用方借出，获取与归还并发时不得把同一连接发给两个租户；等待队列按到达顺序串行授予；租户配额、池上限、排队长度都是硬顶，不能靠追加绕过；快照必须原子读取，恢复要么全成要么全不成；排空期间的归还与关闭必须幂等。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发借还与排空请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

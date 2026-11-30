# batch53-go-app-server-04 / fair_queue_dispatcher

模块路径：`gsb/batch53-go-app-server-04`
包名：`task`
实现文件：`fair_queue_dispatcher.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-app-server-04` 导入实现）

## 题面

多租户网关做限流改造后，两个大租户的批量任务把队列长期占满，小租户的实时请求排队十几秒也轮不到；另一次是运营把某个租户的配额调小，已经排队的请求被整体清掉，用户看到请求凭空消失。还有一类投诉是请求早就过了截止时间，仍占着执行名额不出来。问题落在模块 gsb/batch53-go-app-server-04 的 fair_queue_dispatcher.go，包名 task，类型 FairQueueDispatcher，负责租户请求的入队、加权出队与完成确认。

关键方法签名保持如下：

NewFairQueueDispatcher(cfg QueueConfig) *FairQueueDispatcher
Enqueue(req Request) error
Dequeue() (Lease, bool, error)
Complete(requestID string) error
Fail(requestID string) error
Cancel(requestID string) error
SetWeight(tenant string, weight int) error
SetQuota(tenant string, quota int) error
SetDeadline(requestID string, deadline time.Time) error
Position(requestID string) (int, bool)
Usage(tenant string) TenantUsage
Expire(now time.Time) int
State(requestID string) (string, bool)
Export() ([]byte, error)
Restore(data []byte) error
Stats() DispatcherStats

需要修好的行为：

1. 请求标识或租户为空白返回 ErrInvalidRequest；同一请求标识重复入队返回 ErrRequestExists；被拒绝的请求不占任何名额。
2. 单租户排队数达到配额或配置上限时入队返回 ErrTenantQueueFull；总排队数达到上限返回 ErrQueueFull；租户数达到上限时新租户入队返回 ErrTenantLimit。
3. 下调租户配额只阻止该租户继续入队，已经排队的请求一条都不清退；配额调整对未知租户返回 ErrUnknownTenant。
4. 权重必须为正，零或负数返回 ErrInvalidWeight；未知租户调整权重返回 ErrUnknownTenant；权重只影响长期出队份额，不改变已排队请求在租户内的先后。
5. 出队按权重比例分配长期机会，不允许单个租户连续占用远超其份额；每个请求同一时间只能出队一次，已出队请求不再出现在队列位置里，队列位置从零开始计数。
6. 同一租户内按入队先后出队；出队返回租约，包含请求标识与租户；队列为空时返回未出队标记而不报错。
7. 在途请求数达到上限时继续出队返回 ErrInFlightFull 且不产生租约；完成或失败释放名额后可以继续出队。
8. 完成只接受已出队请求，重复完成或对未出队请求操作返回 ErrInvalidState；失败同样结束租约；未知请求返回 ErrRequestNotFound。
9. 取消只作用于仍在排队的请求，取消后不再出队；对已出队或已结束的请求取消返回 ErrInvalidState；未知请求返回 ErrRequestNotFound。
10. 截止时间可以设在排队或已出队请求上；超过截止时间的排队请求在出队前转为已过期且不占执行名额，已出队请求到期后同样转为已过期并释放执行名额，未到期的不动。
11. 导出要保留队列、权重、在途状态与虚拟完成进度；恢复后权重、排队数与在途状态一致，已过期请求不得回到排队。
12. 空闲租户不累积无限额度，重新活跃时从当前份额开始；权重调整从下一个调度周期生效，已排队请求的顺序不因权重变化整体重排。

硬性约束：入队、出队与完成必须在同一临界区判定，并发入队不得突破单租户配额、总量与租户数上限，同一请求并发出队只能成功一次；快照与恢复必须整体生效，恢复后已过期请求不得重新排队；单租户队列长度、总队列长度、在途请求数与租户数都是硬上限。

验收：在模块目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发入队出队与恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```

# batch53-go-infra-sre2-05 / change_conflict_arbiter

模块路径：`gsb/batch53-go-infra-sre2-05`
包名：`task`
实现文件：`change_conflict_arbiter.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-infra-sre2-05` 导入实现）

## 题面

周五晚上两笔变更撞在一起：一笔要重启订单库，一笔要扩订单库的磁盘，两边都点了执行，结果一台机器上同时跑着停库和扩容脚本，订单中断了四十分钟；另一次紧急修复单插到了排队最前面，却直接抢占了另一笔变更刚占用的独占资源，两套脚本互相踩踏；还有一笔排队超时的变更，第二天凌晨被系统自动放行，值班同学完全不知道。问题定位在模块 gsb/batch53-go-infra-sre2-05 的 change_conflict_arbiter.go，包名 task，类型 ChangeConflictArbiter，请修好变更单的资源占用冲突仲裁。

关键方法签名保持如下：

NewChangeConflictArbiter(cfg ArbiterConfig) *ChangeConflictArbiter
Submit(spec ChangeSpec) (Change, error)
Closure(id string) ([]string, error)
Conflicts(id string) ([]Conflict, error)
Activate(id string, at time.Time) (Change, error)
Complete(id string, at time.Time) (Change, error)
Abort(id, reason string) (Change, error)
Queue() []QueueEntry
Expire(now time.Time) int
StateOf(id string) (Change, error)
Stats() ArbiterStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 提交要求标识与所有者非空，重复标识返回 ErrDuplicateChange，空白输入返回 ErrInvalidChange，被拒绝的提交不得进入队列。
2. 依赖只能指向已提交的变更，未知依赖返回 ErrUnknownChange；提交时计算依赖闭包，闭包按标识升序返回，闭包深度超过上限返回 ErrClosureDepth。
3. 资源集合必须显式声明：缺省未声明视为非法并返回 ErrResourcesUndeclared，显式声明为空集合表示该变更不占资源、与任何变更都不冲突。
4. 激活前再次核对依赖闭包，任一依赖未完成返回 ErrDependencyPending，不得先占资源再等依赖。
5. 独占资源同一时刻最多一个活动变更占用；多个变更共享只读资源不算冲突，只有独占资源互斥。
6. 激活遇到独占冲突返回 ErrResourceConflict，冲突要能按变更、资源与持有者逐条列出，失败不得留下半份预留。
7. 完成变更释放其全部预留，状态变为已完成；完成只接受活动态，其它状态返回 ErrInvalidState。
8. 中止变更释放其全部预留，状态变为已中止；已中止的变更不得复活，重启恢复后它的预留也不得重新出现。
9. 队列顺序为紧急变更优先，其次优先级从高到低，再按提交时间从早到晚；紧急变更可以插队，但仍需等待当前独占资源释放，不能强占。
10. 排队超时转为人工处理，绝不自动激活；超时变更再调激活返回 ErrInvalidState。
11. 单变更资源数、队列长度、闭包深度都是硬上限，闭包深度按最长依赖链的边数计，超限分别返回 ErrTooManyResources、ErrQueueFull 与 ErrClosureDepth，超限不得落库。
12. 快照保存预留关系、队列顺序与变更状态，恢复后队列顺序和活动占用不变；快照损坏返回 ErrBadSnapshot 且不破坏当前状态。

硬性约束：激活、完成与中止并发时以预留状态为准，独占资源的占用判定与预留写入必须在同一临界区完成，同一资源最多产生一个活动持有者；快照必须原子读出，恢复要么全成要么全不成；单变更资源数、队列长度、闭包深度都是硬上限，不能靠无限追加绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发激活与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

模块路径为 `gsb/batch53-go-infra-sre2-05`，根包 `task`，用例位于 `tests/`。

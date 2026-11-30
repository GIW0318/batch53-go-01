# batch53-go-sys-virt-04 / guest_agent_dispatcher

模块路径：`gsb/batch53-go-sys-virt-04`
包名：`task`
实现文件：`guest_agent_dispatcher.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-sys-virt-04` 导入实现）

## 题面

一台虚拟机的来宾代理重连之后，运维平台连续出现三类异常：同一条巡检命令被下发两次，代理执行了两遍并把结果写成两条；一条命令超时终结后，代理迟到的结果又把票据改回已完成，值班同学误以为任务成功；通道重连时平台把已经确认和已经完成的命令又重发了一遍，代理重复执行了清盘脚本。排查发现，命令票据、在途通道与结果缓冲没有放在同一本账上，重连和结果回收各自推进状态。问题落在模块 gsb/batch53-go-sys-virt-04 的 guest_agent_dispatcher.go，包名为 task，类型 GuestAgentDispatcher，测试经 gsb/batch53-go-sys-virt-04 导入。

关键方法签名保持如下：

NewGuestAgentDispatcher(cfg AgentConfig) (*GuestAgentDispatcher, error)
SetNow(now time.Time)
Submit(spec CommandSpec) (SubmitResult, error)
Dispatch() (DispatchResult, error)
Cancel(ticketID string) error
Acknowledge(ticketID string) (Ticket, error)
Complete(result AgentResult) error
Result(ticketID string) (Ticket, error)
Reconnect() ([]Ticket, error)
ReapTimeouts() ([]Ticket, error)
Inflight() InflightView
Ticket(id string) (Ticket, bool)
DrainResults() []Ticket
Stats() DispatcherStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 命令标识与命令体都必须非空，标识在单台虚拟机内唯一；同一标识重复提交返回原票据并标记重复，不重新排队也不重复下发。
2. 同一通道同一时间最多一条在途命令；已有在途时下发返回通道占用，不得并行下发第二条。
3. 票据只能按排队、已发送、已确认、已完成或失败、已超时的顺序推进；跳步确认或对未知票据操作返回状态错误或未找到。
4. 通道重连只重发尚未确认的命令，已确认或已完成的命令不得重发；重连本身不得改变票据状态。
5. 代理结果只接受一次；已完成票据的重复结果拒绝；已失败或已超时票据的迟到结果只记迟到，不复活票据。
6. 取消只能作用于排队或已发送但未确认的命令；已确认命令的取消被拒绝，票据继续等待结果。
7. 命令超时后票据终结并释放通道，之后到达的结果不得改变票据状态；回收按注入时钟与发送时间判定。
8. 结果查询：排队、已发送、已确认返回结果未就绪；已完成返回票据与结果；失败或超时返回终结错误。
9. 待发队列长度、结果缓冲条数和迟到记录数都有上限，达到上限时提交或结果接收被拒绝并保留现有票据。
10. 快照要包含票据、在途命令、结果缓冲和计数；恢复后已终结票据保持终结，重连状态按未确认命令重建。
11. 回收超时命令一次可以返回多条，按发送时间从早到晚给出；被回收的票据不得继续占用通道。
12. 提交、下发、确认与结果接收必须在同一临界区完成，同一标识的并发提交只能产生一张票据，通道上不得出现两条在途。

硬性约束：队列、结果缓冲与迟到记录是硬上限；同一命令标识的提交和同一通道的下发必须原子裁决；快照必须给出在途、排队与结果缓冲的一致视图，恢复失败不得破坏现有票据。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发提交与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

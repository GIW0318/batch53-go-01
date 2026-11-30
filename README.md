# batch53-go-sys-virt2-01 / container_lifecycle_machine

模块路径：`gsb/batch53-go-sys-virt2-01`
包名：`task`
实现文件：`container_lifecycle_machine.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-sys-virt2-01` 导入实现）

## 题面

凌晨扩容之后，值班同学连续收到三类工单。第一类是两个调度器同时对同一台容器发起启动，节点上出现两份同名进程，监控把两份都算进了容量；第二类是运维在发布面板连点两次停止，第二次直接提示容器不存在，回滚脚本因此中断；第三类更隐蔽，一台机器上的容器进程其实早已退出，平台仍显示运行中，计费按运行时长一直累计，直到用户投诉才被发现。复盘发现，容器的创建、启动、停止与删除没有按代际串行，运行时句柄丢失后也没有用探测结果校正记录，删除过程中的重复请求还会互相踩踏。问题落在模块 gsb/batch53-go-sys-virt2-01 的 container_lifecycle_machine.go，包名 task，类型 ContainerLifecycleMachine，现有方法都还没有实现。

公开接口保持如下：
NewContainerLifecycleMachine(opts MachineOptions, runtime ContainerRuntime) *ContainerLifecycleMachine
Create(id, image string) (ContainerRecord, error)
Start(id string) (ContainerRecord, error)
Stop(id string) (StopResult, error)
Delete(id string) (DeleteResult, error)
Status(id string) (ContainerRecord, error)
List() []ContainerRecord
Reconcile(id string) (ContainerRecord, error)
Snapshot() ([]byte, error)
Restore(data []byte) error
运行时接口 ContainerRuntime 包含 Spawn(id string) (string, error)、Signal(handle string, force bool) error、Probe(handle string) (bool, error)。

需要修好的行为：
1. 标识或镜像为空白时创建返回 ErrInvalidID 或 ErrInvalidImage，被拒绝的请求不得占用任何记录。
2. 重复创建同一标识返回 ErrContainerExists；存活容器数达到 MaxContainers 时返回 ErrContainerLimit。
3. 新建记录的初始状态为 created，代际从 1 起；List 只返回未删除的记录并按标识升序排列。
4. 启动只接受 created 与 stopped 状态；已运行时再次启动返回当前记录，运行时只能被调用一次，不得产生第二个进程。
5. 停止先要求运行时优雅结束，优雅成功时 Graceful 为真且不调用强制结束；优雅失败再强制结束，Graceful 为假、Forced 置真；对 created 状态停止返回 ErrNotRunning。
6. 对已停止的容器再次停止幂等成功，返回当前状态，不重复调用运行时。
7. 从 stopped 再启动进入新一代，代际加一；代际超过 MaxGenerationSpan 时返回 ErrGenerationLimit，且状态保持停止。
8. 运行中的容器不能删除，返回 ErrStillRunning；created、stopped 以及启动失败的记录可以删除，删除后状态为 deleted。
9. 已删除的标识不再出现在 List，查询其状态返回 ErrDeleted；删除结果要记下标识与当时的代际。
10. 快照保存每个容器的状态、代际与句柄标识，恢复后不重新拉起任何容器，已停止的容器保持停止。
11. 恢复必须原子完成，载荷损坏返回 ErrBadSnapshot，且不得破坏当前记录。

硬性约束：同一容器的启动、停止与删除按代际串行，并发调用不得产生两个运行进程，也不得让代际回退；句柄丢失时以探测结果校正状态，探测失败不得把容器误标为运行；运行时句柄为空时不得凭空启动；容器数量与代际跨度都是硬上限，不能靠重建记录绕过；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发生命周期与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```

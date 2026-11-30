# batch53-go-safety-sys-02

## 题面

某托管集群升级后，受限进程发起的系统调用偶尔被卡住数十秒，监督进程对同一条通知重复注入描述符，目标进程退出后注入的描述符没有回收，关闭监听器时还有一批通知悬着没有结论。请在模块 gsb/batch53-go-safety-sys-02 的 seccomp_notify_broker.go 里修好 SeccompNotifyBroker，让通知接收、描述符注入与裁决形成一条确定的状态链。

需要保持的公开入口：NewSeccompNotifyBroker(NotifyConfig) *SeccompNotifyBroker；InstallListener(listenerID string, targetPID int) (Listener, error)；ListenerState(listenerID string) (Listener, error)；ReceiveNotification(listenerID string, notifID uint64, syscall int, waitedMillis int64) (Notification, error)；NotificationContext(notifID uint64) (Notification, error)；InjectFD(notifID uint64, fd int) error；ReclaimFDs(notifID uint64) (int, error)；Decide(notifID uint64, verdict Verdict) error；CloseListener(listenerID string) (int, error)；ReportTargetExit(pid int) (int, error)；PendingSnapshot() ([]byte, error)；RestoreSnapshot([]byte) error。NotifyConfig 的挂起通知上限、单进程注入上限、等待毫秒上限和快照字节上限都要生效。

需要修好的行为：
1. 安装监听器要求标识非空、目标进程号为正，重复标识返回 ErrListenerExists，未知监听器返回 ErrListenerNotFound。
2. 通知号必须非零并全局唯一，创建后与一个监听器绑定，目标进程取监听器的目标进程；同一通知号再次接收，无论换不换监听器，都返回 ErrNotificationIDTaken；监听器已关闭时接收返回 ErrListenerClosed。
3. 系统调用号或等待毫秒为负按非法通知拒绝，等待超过配置上限返回 ErrWaitExceeded，拒绝时不得留下挂起记录。
4. 单个监听器的挂起通知数达到配置上限返回 ErrPendingLimit，超限请求不产生半条记录。
5. 注射描述符必须非负，同一通知重复注射同一号返回 ErrFDAlreadyInjected，只有挂起状态可注射；同一目标进程未裁决的注射总数达到上限返回 ErrInjectionLimit。
6. 裁决只接受继续、拒绝、注入三种值，其他值返回 ErrInvalidVerdict；注入裁决没有任何待注射描述符时返回 ErrNothingToInject。
7. 一条通知只能裁决一次，重复提交同一条通知时必须返回已裁决，不能再次注入描述符。
8. 继续与拒绝裁决要回收该通知暂存的描述符，注入裁决按注射顺序把描述符交给目标进程且只交付一次，交付后暂存区清空。
9. 关闭监听器要让该监听器全部挂起通知统一失败并返回失败条数，之后接收与裁决都返回监听器已关闭。
10. 目标进程在裁决前退出时，它名下挂起通知暂存的描述符要全部回收，这些通知标记为失效，之后的裁决返回 ErrTargetGone。
11. 裁决、关闭监听器和目标退出并发时只能有一个确定结果，不能同时出现已裁决与失效；挂起快照要保留监听器与通知的绑定、暂存描述符与等待信息，恢复后可以继续裁决，坏数据返回 ErrBadSnapshot，超限返回 ErrSnapshotTooLarge。

硬性约束：通知号的一次性与描述符所有权必须由同一把状态锁保护，并发裁决不能重复交付；监听器关闭或目标退出后资源必须归零，重启恢复只恢复挂起部分，不允许把已裁决通知带回。验收以 go test ./... 的十五条用例全部通过为准，不得改动用例、不得跳过、不得按固定输入写死返回值；并发裁决与目标退出要自行构造场景验证；只做本地实现，交付源码、跑测记录和简短说明。

## 运行方式

在任务包根目录执行：

    go test ./...

模块路径：gsb/batch53-go-safety-sys-02
根包名：task
测试包：task（tests 目录，导入路径 gsb/batch53-go-safety-sys-02）
实现文件：seccomp_notify_broker.go

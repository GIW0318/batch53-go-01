# batch53-go-game-other-03

- 模块路径：`gsb/batch53-go-game-other-03`
- 包名：`task`
- 源文件：`notification_center.go`
- 核心类型：`NotificationCenter`

## 题面

赛季结算当天，游戏内通知中心出现三类投诉：同一个活动奖励到账提示被合并了十几次，红点数字却一直停在一；高优先级公告弹出时，原本排在后面的低优先级补偿提示直接消失，客服补发时找不到记录；还有玩家点掉红点后，通知正文跟着不见了，想回看领取条件只能重新找客服。范围是 gsb/batch53-go-game-other-03 的 notification_center.go，核心类型 NotificationCenter，负责按玩家维护通知队列、同键合并、优先级展示、展示位抢占与已读回执。

公开接口：NewNotificationCenter(NotifyConfig) *NotificationCenter；Push(Notification) (PushResult, error)；Merge(playerID, key string, delta int) (Notification, error)；SetPriority(playerID, notificationID string, priority int) error；Show(playerID string) (Notification, error)；Dismiss(playerID, notificationID string) error；Expire(time.Time) int；MarkRead(playerID, notificationID string) error；Query(playerID string) []Notification；Unread(playerID string) int；Snapshot() ([]byte, error)；Restore([]byte) error。

故障与边界：
1. 通知标识、玩家标识或业务键为空必须拒绝，标题为空的条目也不能进入队列。
2. 优先级只接受零到最高优先级之间，越界返回非法优先级；重复的通知标识返回重复通知错误。
3. 到期时刻不晚于创建时刻的请求必须拒绝，不允许创建一开始就过期的通知。
4. 单玩家待展示数与总条目数分别有硬上限，达到上限后新推送返回对应错误，已有条目不受影响。
5. 展示只从待展示条目里挑优先级最高的一个，优先级相同按创建时间先后与标识稳定排序。
6. 展示位被更高优先级通知占用时，低优先级通知让出展示位但保留待展示状态，不直接丢弃。
7. 取消只把条目标记为已取消并释放展示位，条目保留到原到期时刻。
8. 已过期的通知不能再被展示，展示请求返回已过期错误；到期清理返回被清理的条数。
9. 同业务键在合并窗口内合并并累加计数，合并不重置原到期时间，只刷新展示优先级。
10. 已读回执只清红点，不删除通知条目，过期仍按原时刻生效。
11. 快照要保留队列、合并键、已读标记与到期时刻，恢复后不得把已过期通知重新弹出。

硬约束：多个推送协程与展示协程会并发进入，抢占与入队必须在同一临界区内完成，任何时刻查询都不能看到同一展示位上有两个已展示条目；合并计数、重试次数与展示时长都有硬上限，超限按稳定错误处理而不是静默截断；快照恢复后待展示数、红点计数与合并计数必须与恢复前一致。

验收：go test ./... 的 15 条用例全部通过，不得修改测试、跳过用例或按固定输入写死返回值；并发推送与重启恢复需要自行验证；只做本地标准库实现。

## 运行

```bash
go test ./...
```

## 说明

本包只依赖 Go 标准库，入口类型与题面一致。`go test ./...` 覆盖 15 条用例；并发、快照恢复、重启续跑等场景需按题面自行构造验证。

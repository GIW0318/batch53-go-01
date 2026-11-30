# batch53-go-game-other-02

- 模块路径：`gsb/batch53-go-game-other-02`
- 包名：`task`
- 源文件：`presence_registry.go`
- 核心类型：`PresenceRegistry`

## 题面

合服后的第一个周末，好友列表里大量玩家显示在线，私聊却提示对方不在线；有的玩家把状态切成隐身以后，好友看不到他，他自己的会话却提前过期；还有玩家在手机掉线后一分钟内用平板重新登录，系统给全服又播了一次上线通知，公会频道连续刷出两条相同的上线提示。客服只能逐个比对登录日志，仍无法判断谁是主端。范围是 gsb/batch53-go-game-other-02 的 presence_registry.go，核心类型 PresenceRegistry，负责多端会话、在线状态推进、可见性隔离、订阅广播与设备接管。

公开接口：NewPresenceRegistry(PresenceConfig) *PresenceRegistry；Connect(playerID, deviceID, sessionID string) (Session, error)；Heartbeat(playerID, sessionID string) error；Disconnect(playerID, sessionID string) (PresenceView, error)；SetVisibility(playerID, sessionID, visibility string) (Session, error)；Query(playerID string) (PresenceView, error)；VisibleTo(viewerID, playerID string) (PresenceView, error)；Subscribe(observerID, playerID string) error；Transfer(playerID, fromSessionID, toSessionID string) (Session, error)；Expire(time.Time) int；Snapshot() ([]byte, error)；Restore([]byte) error。

故障与边界：
1. 玩家、设备或会话标识为空必须拒绝，重复的会话标识即使属于不同玩家也必须拒绝。
2. 单玩家会话数与全局会话数都有硬上限，达到上限后新连接返回对应错误，已有会话不受影响。
3. 心跳时间不得倒退，倒退的心跳返回稳定错误且不刷新会话。
4. 心跳在超时窗口内视为在线，超过超时窗口但会话仍在时进入离开状态，会话不立刻删除。
5. 最后一条会话断开后才进入离线宽限，宽限期内玩家对外表现为离线，但会话记录仍保留。
6. 可见性只接受可见与隐身两个值，未显式设置时默认可见，其它值返回非法可见性；对不存在或不属于自己的会话设置可见性返回会话不存在。
7. 隐身只影响对外查询结果，不改变会话在线状态与到期时间。
8. 宽限期内重连接回原会话，不重复广播上线事件。
9. 订阅者数量有上限，超过上限的订阅返回订阅者超限，目标玩家的状态变化按事件队列上限缓存。
10. 设备接管把目标会话提升为主会话，旧主会话降级为只读并保留到自然过期，不能立刻删除，也不能同时保留两个主会话。
11. 快照要保留会话、状态、可见性与到期时刻，恢复后不得改变原有主会话归属。

硬约束：心跳、断开、接管与查询会从多个网关协程并发进入，状态推进必须原子，任何一次查询都不能看到半更新的会话集合；事件按玩家串行入队，队列满时拒绝新事件而不是覆盖旧事件；会话与事件队列都有硬上限，快照恢复后计数必须与恢复前一致。

验收：go test ./... 的 15 条用例全部通过，不得修改测试、跳过用例或按固定输入写死返回值；并发心跳与重启恢复需要自行验证；只做本地标准库实现。

## 运行

```bash
go test ./...
```

## 说明

本包只依赖 Go 标准库，入口类型与题面一致。`go test ./...` 覆盖 15 条用例；并发、快照恢复、重启续跑等场景需按题面自行构造验证。

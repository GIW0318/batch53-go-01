# batch53-go-game-other2-03 / achievement_sync_bridge

模块路径：`gsb/batch53-go-game-other2-03`
包名：`task`
实现文件：`achievement_sync_bridge.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-other2-03` 导入实现）

## 题面

客服连续收到三张工单：一名玩家在主机渠道点亮首胜奖杯后，换到电脑渠道又点亮一次，同一成就的奖杯计数变成两；另一名玩家在游戏内看到成就未解锁，渠道侧的奖杯却已经点亮；还有一名玩家的奖杯被手工撤销后，游戏内记录一起消失。核对后发现，映射没配好时同步任务被整条丢弃，回执重复投递又把同一任务算了两次，服务重启后待同步队列整段清空。落点在模块 gsb/batch53-go-game-other2-03 的 achievement_sync_bridge.go，包名 task，类型 AchievementSyncBridge，测试经 gsb/batch53-go-game-other2-03 导入，负责成就定义、渠道映射、解锁、回执、撤销与待同步队列，请修到可用。

关键方法签名保持如下：NewAchievementSyncBridge(config BridgeConfig) *AchievementSyncBridge；SetNow(now time.Time)；RegisterAchievement(achievement Achievement) error；LinkPlatform(platform string, config PlatformConfig) error；Unlock(playerID, achievementID string) ([]SyncResult, error)；ApplyReceipt(platform, receiptID string, status string) error；Revoke(playerID, achievementID, reason string) error；Pending(platform string) ([]SyncTask, error)；Status(playerID, achievementID string) (UnlockState, error)；Achievement(achievementID string) (Achievement, bool)；Platforms() []string；Snapshot() ([]byte, error)；Restore([]byte) error。

需要修好的行为：

1. 注册成就先去掉标识与标题首尾空白，标识或标题为空、点数为负都拒绝；同一标识重复注册报错且不留下定义；成就总数按配置上限硬顶，未配置用默认值。
2. 关联渠道先去掉渠道标识首尾空白，空标识或映射里为空的奖杯标识都拒绝；同一渠道重复关联同一份映射幂等成功，改成不同映射报错且保留原映射；渠道数与单渠道待同步任务数按配置上限硬顶。
3. 解锁要求玩家标识与成就标识非空白，成就必须已注册；首次解锁写入游戏内记录，并按渠道标识升序为每个渠道建一条同步任务。
4. 同一玩家同一成就只解锁一次：重复解锁返回当前同步结果，不新增任务、不改变尝试次数与任务状态。
5. 映射存在该成就时任务带奖杯标识；映射缺失时任务进入待同步并留在队列中，不能丢弃。
6. 回执校验渠道已关联、回执号非空白、状态只接受 accepted 与 rejected，不满足即拒绝且不改变任务。
7. 回执按回执号去重：同一渠道同一回执号重复投递幂等成功，已同步状态、尝试次数与待同步队列都不变。
8. accepted 回执把该渠道最早一条待同步任务置为已同步并累加尝试次数；rejected 回执把该任务留在待同步、累加尝试次数，并把下次尝试时间设为当前时刻加重试间隔。
9. Pending 只返回指定渠道待同步的任务，按任务标识升序；未知渠道报错，没有待同步任务时返回空列表。
10. 撤销要求原因非空白且该玩家该成就已解锁；已撤销的再次撤销报错；撤销只对已同步成功的任务下发，游戏内记录不得删除。
11. 状态查询给出玩家、成就、解锁时刻、是否撤销与全部同步任务，未解锁报错；快照保存成就、映射、解锁、任务、去重键与序号，恢复后队列与去重关系不变。
12. 损坏载荷拒绝且不破坏当前状态；成就数、渠道数、待同步任务数与解锁记录数都是硬上限，超限整笔拒绝，不先写入再裁剪。

硬性约束：注册、关联、解锁、回执、撤销与队列读取在同一临界区内完成，同一玩家同一成就的并发解锁只能产生一套任务；回执去重键在并发下不得重复计入；快照原子读取，恢复要么全成要么全不成，重启后已同步状态与去重键不得丢失。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发解锁与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

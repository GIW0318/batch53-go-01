# batch53-go-game-dev2-03 / guild_tech_tree

模块路径：`gsb/batch53-go-game-dev2-03`
包名：`task`
实现文件：`guild_tech_tree.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-dev2-03` 导入实现）

## 题面

新赛季公会副本开荒前夜，主力公会发现自己点亮的两个高阶节点在维护后同时回到了未解锁状态，已经投入的贡献点却按重置处理扣走了一大截；另一家公会的会长连续点击升级按钮，同一节点一次扣了两份贡献，等级却只涨了一级；还有成员退会后，公会池里的点数一夜之间变成负数。问题集中在模块 gsb/batch53-go-game-dev2-03 的 guild_tech_tree.go，包名 task，类型 GuildTechTree，这属于缺陷修复。

关键方法签名保持如下：
NewGuildTechTree(maxNodes, pointCap, refundPercent int, respecCooldown time.Duration) *GuildTechTree
SetNow(now time.Time)
Register(node TechNode) error
SetGuildLevel(level int) error
Contribute(playerID, nodeID string, points int) error
Unlock(nodeID string) error
Upgrade(nodeID string) error
Respec() error
State() (TechState, error)
PlayerPoints(playerID string) (int, error)
Leave(playerID string) error
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 节点标识为空、逐级成本表为空、任一成本非正或公会等级门槛为负的登记返回 ErrInvalidNode；标识重复返回 ErrDuplicateNode；前置节点尚未登记返回 ErrUnknownNode；公会等级非正时设置返回 ErrInvalidGuildLevel。
2. 节点总数达到上限后再登记返回 ErrNodeCap，已登记节点及其等级不受影响。
3. 贡献按玩家累计并进入公会共享池；玩家或节点标识为空白返回 ErrInvalidArgument，节点未登记返回 ErrUnknownNode，点数非正返回 ErrInvalidPoints。
4. 共享池不得超过贡献点上限，本次贡献会使总量越界时整笔拒绝并返回 ErrPointCap，池余额与玩家累计都保持不变。
5. 解锁要求节点尚未解锁且公会等级不低于节点门槛，公会等级不足返回 ErrGuildLevelTooLow，重复解锁返回 ErrInvalidState，共享池不足支付首级成本时返回 ErrInsufficientPoints。
6. 升级要求节点已解锁且未达等级上限，达到上限返回 ErrMaxLevel，未解锁返回 ErrInvalidState；成本表档位数即等级上限，解锁扣第一档，升级按目标等级扣对应档位，扣减后余额不得为负。
7. 节点只能在前置节点达到要求等级后解锁，前置未达标返回 ErrPrerequisiteUnmet。
8. 重置把全部节点等级清零，按构造时的返还比例把对应贡献点退回共享池且不超过上限，并进入冷却；冷却期内再次重置返回 ErrRespecCooldown，重置次数累计到状态里。
9. 退会时从共享池扣除该玩家累计贡献中尚未消耗的部分，扣除额不超过当前池余额，已消耗部分不退还也不影响已有等级；未贡献过的玩家退会返回 ErrUnknownPlayer。
10. 同一节点并发升级只能成功一次，其余请求返回状态错误，等级最多提升一级，共享池只扣一次。
11. State 返回公会等级、共享池余额、各节点等级、重置次数与冷却截止，等级表列出全部已登记节点且未解锁记为 0，返回值是独立副本；PlayerPoints 返回该玩家累计贡献。
12. 快照保存节点定义、等级、共享池、玩家贡献、公会等级与重置冷却；恢复到用不同上限构造的实例后仍以快照为准，未完成的状态与快照时点一致，载荷损坏返回 ErrBadSnapshot 且不改动现有科技树。

硬性约束：贡献、解锁、升级与退会必须在同一临界区完成，并发贡献不得丢失或重复累加；同一节点的并发升级只能扣一次成本；节点数、单节点等级、贡献点上限与退款比例都是硬边界，超出只能拒绝不能截断；快照原子读取，恢复要么全成要么全不成。

验收：在包目录执行 go test ./...，十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发贡献与重启恢复请自行构造场景核验，只做本地实现，测试经 gsb/batch53-go-game-dev2-03 导入实现。

## 运行方式

在包目录执行：

```bash
go build ./...
go vet ./...
gofmt -l .
go test ./... -count=1
```

题目要求 `go test ./...` 的十五个用例全部通过；不要修改 `tests/` 下的用例、不要跳过、不要按固定输入写死结果。

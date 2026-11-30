# batch53-go-game-av2-05 / spectral_repair_editor

模块路径：`gsb/batch53-go-game-av2-05`
包名：`task`
实现文件：`spectral_repair_editor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-av2-05` 导入实现）

## 题面

播客后期把一段有咔哒声的采访送去修复，导出成片里咔哒还在，反而多了几处空洞；同一段音频连着修复两次，第二次明显比第一次闷；撤销一次之后，更早那一版反而撤不回来了，只能整段重新修。问题落在模块 gsb/batch53-go-game-av2-05 的 spectral_repair_editor.go，类型 SpectralRepair，包名 task，测试通过 gsb/batch53-go-game-av2-05 导入。请把这条标记与提交链路修好。

公开签名保持如下：

NewSpectralRepair() *SpectralRepair
LoadClip(clip Clip) error
AddRegion(region Region) (RegionID, error)
RemoveRegion(id RegionID) error
Analyze(region RegionID) (RepairPlan, error)
Preview(plan RepairPlan) (Audio, error)
Commit(plan RepairPlan) (CommitID, error)
Undo(commit CommitID) error
SetNoiseProfile(profile NoiseProfile) error
SetStrength(strength float64) error
Regions() []Region
Current() Audio
Stats() RepairStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 载入片段校验标识、采样率、样本数与时长上限，非法返回 ErrInvalidClip；新片段载入后区域、提交与撤销记录全部清空，当前音频回到新片段的原始样本；没有片段时打标或分析返回 ErrNoClip。
2. 区域校验起点、终点、频段上下界与奈奎斯特上限，非法返回 ErrInvalidRegion；区域总数超上限返回 ErrRegionLimit；区域标识按插入顺序分配且不回收，删除未知标识返回 ErrUnknownRegion。
3. 修复只作用于标记区域，区域之外的采样逐样本不变；区域重叠时按并集只衰减一次，重叠部分的修复强度不叠加。
4. 咔哒按相邻采样的瞬时跳变识别，嗡声按噪声轮廓列出的窄带频率识别，同一区域两者同时命中时先咔哒后嗡声。
5. 分析与预览返回的音频长度必须与当前片段一致；预览不改变已提交音频，只累计预览次数；统计返回区域数、提交数、撤销次数、撤销栈深度与预览次数。
6. 应用计划要求片段一致、区域非空且已识别出修复类型，空计划返回 ErrEmptyPlan，跨片段返回 ErrForeignClip，区域越界返回 ErrInvalidRegion。
7. 单次预览覆盖的总样本数有上限，超限返回 ErrPreviewTooLong，且不改变任何状态。
8. 提交把修复写入当前音频并记录一条可撤销记录；提交标识从 1 开始按顺序递增，重复提交必须产生新的记录。
9. 撤销只允许撤销最新一条提交，其他提交返回 ErrNotLatestCommit；未知或已撤销的提交返回 ErrUnknownCommit；撤销后音频回到该次提交之前。
10. 撤销栈有上限，超出时淘汰最老一条，被淘汰的提交不再可撤销，但已经写入的音频不回退。
11. 强度与噪声轮廓都有合法区间，越界返回 ErrInvalidStrength 或 ErrInvalidNoise；噪声轮廓更新只影响之后的提交，不追溯修改已提交片段。
12. 快照保存片段、区域、强度、噪声轮廓、提交与撤销栈，恢复后当前音频与提交计数一致且撤销仍然可用，未提交的预览不会复活；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态。

硬性约束：载入、打标、提交、撤销与预览会被多个协程并发调用，同一片段上的提交必须串行，任何时刻读方只能看到提交前的完整音频或提交后的完整音频；区域数、撤销栈深度与单次预览时长都是硬上限，不能靠追加记录绕过；快照必须原子读取，恢复要么整份生效要么返回错误。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定样本写死结果；并发提交与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

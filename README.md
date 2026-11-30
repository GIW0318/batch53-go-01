# batch53-go-game-render2-01 / foliage_wind_director

模块路径：`gsb/batch53-go-game-render2-01`
包名：`task`
实现文件：`foliage_wind_director.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-render2-01` 导入实现）

## 题面

入夏版本上线后，草坡和树丛一遇阵风就像被同一只手从根部推倒：整片植被朝同一方向倒，风停后又齐刷刷弹回，近处灌木几乎折到地面，远处山坡却纹丝不动。美术把同一片植被复制到三个片区，摆动节奏完全一样，看不出自然差异；切换远景时树冠先缩小再突然跳回原尺寸，画面闪一下。更麻烦的是调完一个片区强度，隔壁片区跟着变；查询与修改同时发生时，还能读到一半新一半旧的参数。问题落在模块 gsb/batch53-go-game-render2-01 的 foliage_wind_director.go，包名 task，类型 FoliageWindDirector，测试经 gsb/batch53-go-game-render2-01 导入。

关键方法签名保持如下：

NewFoliageWindDirector(cfg DirectorConfig) *FoliageWindDirector
SetNow(now time.Time)
RegisterPatch(patch PatchSpec) (PatchID, error)
SetWind(field WindField) error
SetStiffness(patch PatchID, stiffness float64) error
SetPhase(patch PatchID, seed uint64) error
Bend(patch PatchID, at time.Time) (BendState, error)
SetLod(patch PatchID, level int) error
Crossfade(patch PatchID, from, to int, duration time.Duration) error
SetBudget(patch PatchID, instances int) error
Query(patch PatchID) (PatchState, error)
Reset(patch PatchID) error
Snapshot() ([]byte, error)
Restore([]byte) error

需要修好的行为：

1. 片区名称非空白且唯一；实例距离或高度为负、实例列表为空、数量超过单片区上限的登记整条拒绝，被拒登记不占编号，不影响已有片区。
2. 风场全局共享，方向、强度、阵风幅度与周期必须合法；非法风场拒绝，当前风场保持原样。
3. 风场切换不得瞬间跳变，从设置时刻起在过渡窗口内连续变化，窗口结束才采用新方向与强度；同一时刻结果必须一致。
4. 风场强度为零时所有实例的弯曲位移为零；各实例相位落在零到一之间，同种子且同实例规格的两个片区相位逐项一致，换种子后至少一处不同。
5. 弯曲强度是片区独立参数，调大后同一时刻位移总量增大，调到零则完全静止；根部顶点保持不动，只有上半段按高度权重偏移；强度为负或非有限值要拒绝且不改写原值。
6. 实例预算只能在一到本片区实例数之间；不足时按距离由近及远保留，距离相同保留登记顺序靠前者；参与弯曲的实例编号按升序给出。
7. 级别只允许零到三；提高级别时参与实例变稀疏但仍覆盖整个片区，查询能读到当前级别，越界直接拒绝。
8. 淡化只接受与当前级别相符的起点、不同的终点和不长于上限的正时长；淡化期间两级同时参与且总权重归一，不出现密度或亮度跳变，进度从零连续增长，结束后当前级别切到终点且进度归零。
9. 同一片区的修改、求值和查询必须串行，快照读取也在同一临界区完成，并发下不能出现半新半旧的片区。
10. 片区数、单片区实例数、交叉淡化时长与单片区预算都是硬上限；超限请求不得部分生效。默认强度为一、种子为一、零级、预算等于实例数，重置只回到这些登记值，不改变全局风场。
11. 快照保存风场与过渡起点、各片区种子、强度、级别、淡化进度和预算；被预算裁掉的实例不参与弯曲，也不写入快照；恢复后同一时刻结果逐项一致，载荷损坏返回 ErrBadSnapshot 且不破坏当前状态。

硬性约束：所有修改、求值与查询共用同一临界区，并发下不得突破片区数、实例数与预算上限；快照必须原子读取，恢复要么全部成功要么全部失败，重启后风场过渡、种子、级别和淡化进度不得丢失；实例数、级别与预算都是有界值，不能靠追加实例绕过。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发修改与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

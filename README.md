# batch53-go-game-dev-02 / hazard_spread_warden

模块路径：`gsb/batch53-go-game-dev-02`
包名：`task`
实现文件：`hazard_spread_warden.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-dev-02` 导入实现）

## 题面


入夜后营地东侧先起火，值守同学看到火苗跳过一排沙袋烧到草垛，另一侧却在雨后仍按原速度蔓延，等到天亮统计时，同时燃烧的格数早已超过服务器设定，浓烟格把整块地图压成一片灰。问题集中在模块 gsb/batch53-go-game-dev-02 的 hazard_spread_warden.go，核心类型 HazardSpreadWarden，负责二维火场的格子相位、风向、燃料、湿度、降雨与隔离带。

公开接口保持如下：NewHazardSpreadWarden(cfg FireConfig) (*HazardSpreadWarden, error)；SetCell(x, y int, spec CellSpec) error；Ignite(x, y int) error；Extinguish(x, y int) error；Advance(ticks int64) (AdvanceReport, error)；SetWind(deg, strength int) error；SetRain(level int) error；PlaceBarrier(x, y int) error；RemoveBarrier(x, y int) error；QueryCell(x, y int) (CellView, error)；Stats() FireStats；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为：

1. 网格宽高、扩散预算、同时燃烧上限、燃料消耗与灭火上限必须为正，燃料与湿度取零到一百；非法配置返回 ErrInvalidConfig，越界坐标返回 ErrOutOfBounds，负湿度或超范围燃料返回 ErrInvalidCell。
2. 点火只接受 unburned、无隔离带且燃料大于零的格子；隔离带返回 ErrBarrier，空燃料或已经烧穿的格子返回 ErrNotIgnitable。
3. 点火后先进入 igniting，紧接着的推进周期只把 igniting 转成 burning，不消耗燃料也不扩散；从再下一个周期起，burning 每周期按配置消耗燃料，耗尽转 smoldering，再下一周期转 charred。
4. 每个推进周期从周期开始时已是 burning 的格子向邻格扩散，本周期刚转入 burning 的格子从下一周期才参与，顺风方向优先占用扩散预算，风向角以零度指向正东、九十度指向正北，风力取零到十；预算用尽后其余候选保持原状态。
5. 同时处于 igniting 与 burning 的格子总数受上限约束，达到上限后不再新增引燃，推进报告要体现触顶。
6. 燃料为零或湿度已饱和的邻格不参与引燃；隔离带阻断引燃与扩散，已经存在的燃烧格不受隔离带反向影响。
7. 斜向引燃只在两侧正交格都具备可燃条件时发生，单侧可燃不得跨角点火。
8. 降雨取零到三，只降低引燃概率与缩短燃烧时长，不直接把已经进入 burning 的格子扑灭或改成 charred。
9. 隔离带被拆除后不补燃已经 charred 的格子，只允许从当前燃烧前沿重新引燃。
10. 每个推进周期有灭火请求上限，超出的 Extinguish 返回 ErrExtinguishBudget；下一推进周期恢复额度，对非燃烧格灭火返回 ErrNotBurning。
11. 快照保留燃料余量、燃烧相位、风向与强度、降雨和隔离带；恢复失败返回 ErrBadSnapshot 且不得改动当前火场。
12. 并发推进与查询必须看到完整的邻接状态，统计中的各相位计数之和始终等于网格总面积。

硬约束：推进、灭火与查询必须在同一临界区完成，任何查询都不得看到半格已烧、半格未烧的邻接结果；快照必须原子读取，恢复要么全成要么全不成，重启后燃料、相位、风向与隔离带不得丢失；同一格重复点火、已烧穿格再点火与窗口外灭火都要返回稳定错误，不能靠静默成功绕过；每个周期的扩散预算、同时燃烧格数与灭火请求数都是硬上限，不能无限追加。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发推进与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

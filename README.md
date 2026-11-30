# batch53-go-game-render2-03 / stroke_mesh_builder

模块路径：`gsb/batch53-go-game-render2-03`
包名：`task`
实现文件：`stroke_mesh_builder.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-render2-03` 导入实现）

## 题面

图标管线换新后，画布上的圆角按钮开始出问题：细线在尖角处冒出一根长刺，接头内侧却缺了一块；虚线沿闭合环形路径走完一圈，首尾多出一小段实线，位置还对不上；同一个图标放大两倍再缩回原尺寸，边缘比第一次糊，像复用了旧网格；曲线在近距离能看出明显折线，把容差调小画面却不变。点选也不对，明明点在虚线空隙里，按钮还是被选中。问题落在模块 gsb/batch53-go-game-render2-03 的 stroke_mesh_builder.go，包名 task，类型 StrokeMeshBuilder，测试经 gsb/batch53-go-game-render2-03 导入。

关键方法签名保持如下：

NewStrokeMeshBuilder(cfg BuilderConfig) *StrokeMeshBuilder
SetStyle(style StrokeStyle) error
AddPath(path Path) (PathID, error)
Build(path PathID, transform Transform) (Mesh, error)
BuildAll(transform Transform) (Mesh, error)
Measure(path PathID) (float64, error)
SetTolerance(tol float64) error
CacheStats() CacheStats
Invalidate(path PathID) error
SetCacheLimit(n int) error
HitTest(path PathID, p Vec2) (bool, error)
Snapshot() ([]byte, error)
Restore([]byte) error

需要修好的行为：

1. 线宽必须为正且有限；接头与端点样式只能取支持的几种；斜接限制不得小于一；虚线模式必须成对给出、每一项为正，否则整次拒绝并保留原样式。
2. 路径名称必须非空白且唯一；每条路径至少一段、不超过段数上限；段类型必须受支持，所有坐标有限；零长度段允许存在；超限路径整条拒绝，不占编号。
3. Measure 返回中心线长度：直线段按端点距离累计，闭合路径补上末点到首点的一段，零长度段贡献零；未知路径返回 ErrPathNotFound。
4. 单段直线在无虚线、平头端点下展开为恰好四个顶点、两个三角形，所有索引落在顶点范围内，同一输入重复构建逐顶点一致；BuildAll 按登记顺序拼接各路径网格并偏移索引。
5. 变换的缩放必须为正且有限，平移分量必须有限；线宽随缩放一起放大，非法变换整次拒绝。
6. 容差必须为正且不超过上限；曲线按弧长细分，容差收紧后同一曲线的顶点数必须增加；非法容差拒绝且不改变当前值。
7. 虚线沿整条路径累计：偏移量表示在起点前先行消耗的图案长度，正值让第一段实线从起点之后开始；只有实线段产生几何，路径末尾不足一段时按剩余长度生成；零长度段不推进相位。闭合路径走完一圈后，相位余量并入第一段而不是丢弃。
8. 斜接超过限制时，整个接头回退为平接，不在相邻两段上各自补一个小角；接头样式与端点样式只影响对应位置，不改变其余段的宽度。
9. 缓存键要同时反映路径内容、样式与缩放；命中缓存不得改变路径版本，失效只能由路径内容或样式变更触发。缓存上限可调为零以关闭缓存，超限按最近最少使用淘汰。
10. HitTest 按点到中心线的距离与半线宽比较，闭合路径包含收尾边，虚线空隙不额外豁免；未知路径返回 ErrPathNotFound。
11. 快照保存样式、路径、容差、路径版本、缓存上限与缓存键，恢复后同一路径重建出的网格逐顶点一致；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态。缓存读写按路径分段加锁，路径数、段数、顶点数与缓存条目都是有界值。

硬性约束：同一路径的构建与缓存更新必须串行，不同路径可并行；缓存淘汰后重建结果必须与首次构建逐顶点一致，不能依赖外部输入重新解析；快照读取原子完成，恢复要么全部成功要么全部失败，重启后样式、路径与容差不得丢失。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发构建与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

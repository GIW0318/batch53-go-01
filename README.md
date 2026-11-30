# batch53-go-game-av-02 / matte_extraction_planner

模块路径：`gsb/batch53-go-game-av-02`
包名：`task`
实现文件：`matte_extraction_planner.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-av-02` 导入实现）

## 题面

绿幕棚的广告片进入合成环节后，客户连续退回三版：人物发梢在蓝背景前被削成一圈硬边，头发中段整片消失；白衬衫的肩部泛出一层绿，调色师怎么拉都去不掉；更麻烦的是一次棚内重新布光后，已经确认好的镜头被自动采样改掉了键色，前面十几条合成全部要重做。棚里和外包合成两条产线共用同一套镜头参数，任何一次自动改动都会连带影响已经交付的成片。落点在模块 gsb/batch53-go-game-av-02 的 matte_extraction_planner.go，类型 MatteExtractionPlanner，包名 task，请把这条抠像链路修好。

公开签名保持如下：

NewMatteExtractionPlanner(cfg MatteConfig) *MatteExtractionPlanner
SetKeyColor(shot string, c RGB) error
SampleBackground(shot string, points []RGB) (SampleResult, error)
BuildMatte(shot string, f Frame) (Matte, error)
RefineEdge(shot string, m Matte, radius int) (Matte, error)
Despill(shot string, m Matte, f Frame, iterations int) (Frame, error)
LightWrap(shot string, edge RGB, bg RGB, strength float64) (RGB, error)
Composite(shot string, fg Frame, bg Frame, m Matte) (Frame, error)
LockShot(shot string) error
Query(shot string) (ShotInfo, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 键色三个分量都必须落在零到一之间，越界返回 ErrInvalidKeyColor；镜头名为空白返回 ErrInvalidShot，未建立的镜头查询返回 ErrUnknownShot。
2. 背景采样少于下限返回 ErrTooFewSamples；同一批完全一致的采样要给出该颜色作为键色，均匀度接近一，并记录采样次数。
3. 生成遮罩前校验宽高与像素数一致，不一致返回 ErrDimensionMismatch；单帧像素总数超过分辨率上限返回 ErrMatteTooLarge。
4. 与键色完全一致的像素 alpha 取零，与键色明显不同的像素 alpha 取一；发丝、运动模糊这类介于两者之间的区域保留中间 alpha，不得为了去噪直接二值化。
5. 整帧都被判为背景时返回 ErrAllTransparent，不产出空遮罩。
6. 帧带场景切换标记时返回 ErrSceneCut；遮罩版本每次成功生成递增，查询返回最新版本。
7. 边缘细化半径只接受一至上限之间，零、负数或超限返回 ErrInvalidEdgeRadius；细化成功版本继续递增。
8. 溢色抑制迭代次数只接受一至上限之间，零或超限返回 ErrInvalidDespill；抑制只调整边缘带的色度，不得改变已确认前景的亮度。
9. 光包裹强度只接受零到上限之间，越界返回 ErrInvalidLightWrap。
10. 合成按 alpha 把前景叠到背景上，三者宽高必须一致；遮罩必须属于当前镜头。
11. 同一镜头重复锁定返回 ErrAlreadyLocked；锁定后重新采样只更新建议值，不直接覆盖已锁定的键色与遮罩。
12. 快照保留键色、遮罩版本、边缘参数、采样结果与锁定状态，恢复失败的旧遮罩保持不变，载荷损坏返回 ErrBadSnapshot。

硬性约束：遮罩分辨率、采样点数、边缘细化半径、溢色迭代次数与每帧处理预算都是硬上限，超限报错而不是截断；并发生成遮罩时版本号必须唯一递增，调参与合成看到同一镜头版本；快照要么完整读取要么完全失败，采样点、边缘参数与锁定状态在进程重启后必须原样回来，不能因为恢复失败退回默认值。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发版本推进与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

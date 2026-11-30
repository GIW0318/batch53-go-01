# batch53-go-game-av-05 / binaural_hrtf_renderer

模块路径：`gsb/batch53-go-game-av-05`
包名：`task`
实现文件：`binaural_hrtf_renderer.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-av-05` 导入实现）

## 题面

更新头部追踪固件后，VR 训练场景里的声音开始乱跑：玩家原地转头，正前方的讲解声始终贴在左耳，摘下头显再戴上又恢复；换了一套更高精度的头相关滤波器组，切换瞬间耳机里啪一声，随后一两秒内声音像被撕成两半；同屏十几个声源一起响时，近处的脚步反而被远处的人群盖住，音频线程也顶到了预算上限。落点在模块 gsb/batch53-go-game-av-05 的 binaural_hrtf_renderer.go，类型 BinauralHrtfRenderer，包名 task，请把这条双耳渲染链路修好。

公开签名保持如下：

NewBinauralHrtfRenderer(cfg HRTFConfig) *BinauralHrtfRenderer
LoadFilterSet(fs FilterSet) error
AddSource(s Source) error
MoveSource(id string, az, el, dist float64) error
SetListener(l Listener) error
TrackHead(yaw, pitch, dtMs float64) (Listener, error)
SetTrackingLost(lost bool) error
Render() (RenderFrame, error)
Crossfade() (float64, error)
Budget() (RenderBudget, error)
Query(id string) (SourceState, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 滤波器组名称不能为空，采样率只接受八千到十九万二，抽头数只接受一至上限，方位表不能为空且每个方位落在正负一百八十度内，越界返回 ErrInvalidFilterSet；未加载滤波器组就渲染或查询交叉淡化返回 ErrNoFilterSet。
2. 声源标识不能为空，方位取正负一百八十度，仰角取正负九十度，距离必须为正，增益只接受零到一，越界返回 ErrInvalidSource；重复标识返回 ErrDuplicateSource，声源数量超过上限返回 ErrSourceLimit。
3. 移动未知声源返回 ErrUnknownSource，移动后的方位、仰角或距离越界返回 ErrInvalidSource；查询返回该声源当前的位置与相对听者的方位。
4. 听者偏航与翻滚取正负一百八十度、俯仰取正负九十度，越界返回 ErrInvalidListener。
5. 头部追踪的时间步长必须为正，零或负数返回 ErrInvalidDelta；单步转动角度受角速度上限约束，超出部分不得一次跟到位。
6. 头部追踪丢失时保持最后有效姿态并标记降级，不得把声源瞬间转到正前方。
7. 渲染时按优先级从高到低、同优先级按距离从近到远挑选同时卷积的声源，超出卷积预算的声源标记为虚拟化，不得从结果里消失。
8. 每个声源的相对方位由声源方位减去听者偏航得到，相对仰角同理，结果落在正负一百八十度内。
9. 滤波器组切换要走交叉淡化，淡化完成前保留旧组输出，不得中途直接换组。
10. 交叉淡化进度从零单调推进到一，渲染帧数达到淡化时长后必须完成；同时插值的声源数受每帧插值上限约束。
11. 超出卷积预算的声源恢复时从当前方位重新开始，不补算历史。
12. 快照保留滤波器组版本、声源方位、听者姿态、追踪状态、渲染帧计数与淡化进度，恢复后按同一姿态继续渲染；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态。

硬性约束：同时卷积的声源数、滤波器长度、每帧插值次数与交叉淡化时长都是硬上限，超出按距离与优先级虚拟化而不是无限追加；并发移动声源与渲染必须看到同一帧的听者姿态，渲染计数与声源表不得出现半更新；快照必须原子读取，恢复要么全成要么全不成。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发移动与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

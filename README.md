# batch53-go-game-av2-03 / mic_array_aligner

模块路径：`gsb/batch53-go-game-av2-03`
包名：`task`
实现文件：`mic_array_aligner.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-av2-03` 导入实现）

## 题面

直播连线的四麦阵列换到新场馆后，导播发现人声在左右声道之间来回飘，同一句话被对齐成两个时间点；安静段落里空调噪声被当成声源参与估计，阵列平均后的延迟每天漂一点，第三天已经差了半个字；某一路麦克风临时拔掉再插回，配置明明没变却整场都不对齐。问题落在模块 gsb/batch53-go-game-av2-03 的 mic_array_aligner.go，类型 MicArrayAligner，包名 task，测试通过 gsb/batch53-go-game-av2-03 导入。请把这条校准与对齐链路修好。

公开签名保持如下：

NewMicArrayAligner() *MicArrayAligner
SetLayout(layout ArrayLayout) error
Layout() (ArrayLayout, bool)
SetMaxDelay(n int) error
SetReference(channel int) error
Reference() int
Calibrate(frames []Frame) (Alignment, error)
Delay(channel int) (int, error)
Coherence(channel int) (float64, error)
Align(frame Frame) (Frame, error)
TrackDrift(frame Frame, now time.Time) (DriftState, error)
Reset(channel int) error
Stats() AlignStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 布局校验声道数、采样率、块长与阵元坐标个数，任何一项越界或坐标个数与声道数不符都返回 ErrInvalidLayout；没有设置布局就校准返回 ErrNoLayout；初始参考通道为零号。
2. 校准至少需要一帧且不得超过帧数上限，空输入返回 ErrNoFrames，超限返回 ErrTooManyFrames；每帧的通道数与块长必须与布局一致，否则返回 ErrFrameShape。
3. 校准按参考通道估计每个通道的整数延迟、极性与相干度：延迟是该通道相对参考通道滞后的采样数，极性相反记为负一，相干度落在零到一之间，参与投票且相干度达标的通道记为可信。
4. 参考通道自身延迟恒为零；切换参考通道后，其余通道的延迟按新参考重新计算。
5. 对齐按整数延迟前移各通道并应用极性，输出与输入使用同一块边界，移出块边界的采样补零；亚采样相位只写入校准结果，不参与对齐输出，保证同一块逐采样可复现。
6. 静音或相干度低于阈值的通道不参与延迟投票，保留上一次有效延迟，同时在统计里标记为不可信，不计入阵列平均。
7. 运行中按块跟踪漂移，延迟变化在一个采样以内按跟踪修正，超过一个采样按重新校准处理，不能逐块硬切；跟踪结果返回变化最大的通道。
8. 延迟估计范围受最大延迟约束，越界参数返回 ErrInvalidMaxDelay；通道号越界一律返回 ErrInvalidChannel。
9. 单通道重置只清该通道的延迟与相干度，其他通道保持不变；被重置通道在重新校准之前查询返回 ErrNotCalibrated。
10. 通道被移除后其延迟记录保留到下一次校准，重新加入时先校验布局再复用。
11. 统计返回通道数、校准次数、跟踪块数、重新校准次数、不可信通道数与最大延迟。
12. 快照保存布局、参考通道、延迟表与漂移状态，恢复后同一块的输出逐采样一致；载荷损坏返回 ErrBadSnapshot 且不破坏当前状态。

硬性约束：校准、跟踪、重置与查询会被多个协程并发调用，同一通道的延迟更新必须串行，任何时刻读方只能看到完整的旧延迟表或完整的新延迟表；通道数、最大延迟、校准帧数与块长都是硬上限，不能靠追加通道绕过；快照必须原子读取，恢复要么整份生效要么返回错误。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定延迟写死结果；并发校准与重启恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

# batch53-go-game-av2-01 / voice_activity_segmenter

模块路径：`gsb/batch53-go-game-av2-01`
包名：`task`
实现文件：`voice_activity_segmenter.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-av2-01` 导入实现）

## 题面

客服录音入库后，质检组发现切出来的语音段两头都被削掉：一句话开头的爆破音消失，句尾的轻声直接被判成静音；同一段录音在安静机房和空调房里切出来的段数也完全不一样，安静房间把整段并成一条，嘈杂房间却切成十几截，转写引擎拿到的文本自然对不上。问题落在模块 gsb/batch53-go-game-av2-01 的 voice_activity_segmenter.go，类型 VoiceActivitySegmenter，包名 task，测试通过 gsb/batch53-go-game-av2-01 导入。请把这条分段链路修好。

公开签名保持如下：

NewVoiceActivitySegmenter(cfg VadConfig) *VoiceActivitySegmenter
DefaultVadConfig() VadConfig
Configure(cfg VadConfig) error
Push(frame AudioFrame) error
Pull() ([]Segment, error)
Flush() error
Segments() ([]Segment, error)
Reset() error
NoiseFloorDB() float64
Stats() VadStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：

1. 配置必须校验采样率、帧长、声道数、进入与退出阈值的大小关系、迟滞帧数、最短段不超过最长段、最长段不超过缓冲上限和段数上限，任何一项越界都返回 ErrInvalidConfig；尚未配置就推帧、取段或收尾返回 ErrNotConfigured；已经推过帧后不允许再改配置，返回 ErrConfigLocked。
2. 每帧的采样率、声道数和样本数必须与配置一致，否则返回 ErrFrameMismatch 且不改变任何计数；帧的起始样本必须等于上一帧结束位置，跳号或倒序返回 ErrFrameGap。
3. 进入语音用进入阈值判定，退出语音用退出阈值判定，两个阈值之间不允许反复进出，判定结果要能稳定停留在当前状态。
4. 段的起点取首个语音帧的起始样本，终点取最后一个语音帧的结束样本，两端都按样本号对齐；一段话跨多次推帧不得被截断，段之间不重叠也不留空隙；段标识从 1 开始按完成顺序递增，段内语音帧数只统计真正判为语音的帧。
5. 段内短静音按迟滞帧数合并，不拆成两段；说话时长不足最短段的碎片整段丢弃，不进入结果也不占段数。
6. 噪声底只在静音帧上缓慢更新，持续说话期间不得被拉高，也不能把稳定语音当成噪声；查询接口返回当前估计值。
7. 连续说话达到最长段上限时，该段立即结束，下一帧从新段开始，切分位置严格相邻。
8. 自上一次成功取段以来累计缓存的帧数（含已结束但尚未取走的段）达到上限后，继续推帧返回 ErrBufferFull，已推入的帧和当前段保持不变，取走段之后可以继续。
9. 保留的段数达到上限后，再产生新段时推帧返回 ErrSegmentLimit，该段不进入结果也不计入统计，不覆盖旧段。
10. 收尾把未完成段按已有语音结束，只允许一次，重复收尾不报错；已收尾的流继续推帧返回 ErrStreamClosed；重置清空帧、段与计数但保留配置，重置后允许重新配置。
11. 统计返回已接收帧数、语音帧数、已产生段数、待取段数与当前缓冲帧数，重置后全部归零。
12. 快照保存配置、噪声底、当前状态和未完成段，恢复到新实例后从断点继续，同一个段的起点与语音帧数不变；载荷损坏返回 ErrBadSnapshot，且不破坏当前状态。

硬性约束：推帧、取段、收尾和重置会被多个协程并发调用，同一流内必须串行推进，任何时刻只能有一个调用消费某一帧；缓冲帧数、段数与段长都是硬上限，不能靠追加缓冲绕过；快照必须原子读取，恢复要么整份生效要么报错，不允许出现半份状态。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定样本写死结果；并发推取与重启续段请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

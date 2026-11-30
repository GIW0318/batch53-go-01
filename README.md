# batch53-go-game-render-01 / atmosphere_lut_baker

模块路径：`gsb/batch53-go-game-render-01`
包名：`task`
实现文件：`atmosphere_lut_baker.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-game-render-01` 导入实现）

## 题面

入秋后连续两周，美术在黄昏关卡里看到天空一半发灰、一半发亮，地平线附近有一条明显接缝；同一批截图里还夹着少量纯黑像素。复现只出现在太阳角度每天都变的烘焙流程上，换一台机器重烘后接缝位置又变了。问题集中在模块 gsb/batch53-go-game-render-01 的 atmosphere_lut_baker.go，类型 AtmosphereLutBaker，包名 task，测试经 gsb/batch53-go-game-render-01 导入。

现有接口保持如下：NewAtmosphereLutBaker(cfg BakerConfig) *AtmosphereLutBaker；SetSun(s Sun) error；SetPlanet(p Planet) error；RequestBake() (BakeRequest, error)；StepBake(steps int) (BakeProgress, error)；Transmittance(altitudeM, zenithDeg float64) (RGB, error)；SampleSky(azimuthDeg, elevationDeg float64) (RGB, error)；Invalidate(kind TableKind) error；Version(kind TableKind) (uint64, error)；Limits() BakerConfig；Stats() BakerStats；SetLimits(cfg BakerConfig) error；Snapshot() ([]byte, error)；Restore(data []byte) error。

需要修好的行为与边界：

1. 太阳高度角只接受负九十到九十度，方位角只接受零到三百六十度，越界或非数值返回 ErrInvalidSun，且不得改动当前参数。
2. 行星浑浊度限定零到二十、海拔限定零到一万米，越界返回 ErrInvalidPlanet。
3. 未设置太阳就请求烘焙返回 ErrSunNotSet，未设置行星参数返回 ErrPlanetNotSet，两者都不得占用在途名额。
4. 同一参数键已有在途烘焙时，第二次请求复用那次烘焙，返回相同的键与当前阶段，不重复占用烘焙预算。
5. 烘焙键由太阳高度角、方位角、浑浊度与海拔共同构成；一次烘焙按透射表、单次散射表、多级散射表的顺序推进，多级散射按配置级数逐级前进。
6. 每次推进最多消化配置的每帧步数，多传的步数留到下次；步数为零或负数返回 ErrInvalidBudget，没有在途烘焙时推进返回 ErrNoBakeInFlight；推进结果给出当前阶段、完成标记、本次消化步数与剩余步数。
7. 未完成的表被采样时返回 ErrTableNotReady；太阳落到地平线以下时只保留环境项、直射项归零，旧太阳方向的表不得继续参与采样。
8. 透射表采样海拔限定零到一万米、天顶角限定零到九十度，越界返回 ErrUvOutOfRange；采样值各通道不得为负，合法参数下总能量为正。
9. 天空采样方位角限定零到三百六十度、仰角限定负九十到九十度，越界返回 ErrInvalidAngles；采样值各通道不得为负，合法参数下总能量为正。
10. 失效一张表要让版本号加一并立即不可采样，未知表类型返回 ErrUnknownTable；单次散射表失效时，多级散射表必须一并标记为过期。
11. 表尺寸、散射级数、每帧步数、在途任务数各有硬上限，超限返回 ErrLimitExceeded 并保留原配置；单次调整传零表示沿用当前值，新建时配置零值取对应默认。
12. 快照保留参数、三张表的版本与未完成阶段，恢复后两者一致；载荷损坏返回 ErrBadSnapshot，且不得破坏当前状态；统计如实反映请求数、完成数、推进步数、复用数、在途数与可用表数。

硬性约束：同一参数键的请求、推进与采样必须在同一临界区完成，采样方只能看到已完成的表，不能读到半张表；每帧步数与在途任务是硬预算，重复请求不能绕过；快照必须一次完整读取，恢复要么全成要么全不成，重启后未完成阶段要能继续推进。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发请求与重启续烘请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

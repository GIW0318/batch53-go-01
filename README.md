# batch53-go-safety-vuln2-05 / padding_oracle_prober

模块路径：`gsb/batch53-go-safety-vuln2-05`
包名：`task`
实现文件：`padding_oracle_prober.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-vuln2-05` 导入实现）

## 题面

护网演练结束前，值班同学交上来的报告说登录接口存在填充预言，可复核时发现同一猜测值的两次响应差异来自前置缓存，换一台出口就复现不了；另一个目标从直连与代理两条入口探测，结论一正一反，报告却只写了疑似存在，既没有分入口留痕，也拿不出可复现的材料。问题集中在模块 gsb/batch53-go-safety-vuln2-05 的 padding_oracle_prober.go，包名 task，类型 PaddingOracleProber，需要补齐轮廓载入、单字节探测、响应分类、基线采样、预言确认、证据解释与预算设置。

关键方法签名保持如下：
NewPaddingOracleProber(cfg ProberConfig) *PaddingOracleProber
LoadProfile(prof CipherProfile) error
AddBaseline(target string, r Response) error
ProbeByte(target string, block int, guess byte, r Response) (ProbeResult, error)
ClassifyResponse(r Response) string
Confirm(target string) (ConfirmResult, error)
Evidence(target string) []EvidenceEntry
SetBudget(target string, max int) error
State(target string) string
Snapshot() ([]byte, error)
Restore(data []byte) error
PurgeTarget(target string) int

需要修好的行为：
1. 轮廓要求目标与入口非空、块长只接受 8 与 16、密文长度为正且是块长的整数倍，否则返回 ErrInvalidProfile；同一目标重复载入返回 ErrDuplicateTarget。
2. 基线至少采样配置条数之后目标才进入探测中，采样不足时探测返回 ErrNotProbing。
3. 响应分类只按状态码与正文标记判断，缓存命中单列一类，成功、填充错误、解密错误、拦截与未知各成一类，正文标记不区分大小写。
4. 缓存命中的响应不计入证据、不消耗预算，也不能作为确认依据。
5. 探测按块号与猜测值定位，块号超出密文块数返回 ErrInvalidBlock；连续探测次数超过预算返回 ErrProbeBudget。
6. 只有同一猜测值上重复出现两次及以上、类别一致且不同于基线类别的差异，才可作为确认候选。
7. 只出现一次的差异只能记为不可复现，结论保持探测中，既不升级也不排除，理由记为 not_reproducible。
8. 没有任何差异且预算尚未耗尽时结论为已排除，理由记为 no_difference；预算耗尽且没有可复现差异时只能给出证据不足。
9. 同一密文在两条入口上结论不一致时按入口分别留痕并各自给出结论，不取多数。
10. 证据按探测顺序编号，保留目标、入口、块号、猜测值、类别与序号，导出顺序稳定，编号从 1 开始。
11. 单目标探测次数、并发目标数与证据条目数都是硬上限，超限停止新探测并保留已有结论。
12. 快照保留轮廓、基线、证据、预算余量与状态，恢复后继续探测不得重复使用已消耗的预算。

硬约束：同一目标的探测计数与证据编号必须原子推进，并发探测不得重复使用同一编号或漏记；确认只在证据可复现时成立，单次差异不得升级结论；探测次数、目标数、证据条目都是硬上限，超限后停止新探测但保留已有结论。进程重启后状态、预算余量与证据要凭快照还原。

验收：在包目录执行 go test ./...，现有十五条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发探测与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```

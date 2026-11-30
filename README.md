# batch53-go-safety-vuln2-01 / range_request_auditor

模块路径：`gsb/batch53-go-safety-vuln2-01`
包名：`task`
实现文件：`range_request_auditor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-vuln2-01` 导入实现）

## 题面

内容分发节点上线新的分段下载后，前端播放器偶尔拿到拼接错位的字节，重试一次又恢复正常；同一份视频在两台边缘节点上计费差出一截，按书写条数算出来的费用比实际传输量高出一倍；还有一次表示长度在源站尚未确定，开区间请求被直接放行，客户端拿到空响应，值班同学却查不到任何拒绝原因。问题集中在模块 gsb/batch53-go-safety-vuln2-01 的 range_request_auditor.go，包名 task，类型 RangeRequestAuditor，需要补齐区间解析、归一、可行性判定、字节结算与解释输出。

关键方法签名保持如下：
NewRangeRequestAuditor(cfg AuditorConfig) *RangeRequestAuditor
SetPolicy(resource string, p RangePolicy) error
RegisterRepresentation(resource, validator string, size int64) error
ParseRange(header string) ([]RangeSpec, error)
Normalize(specs []RangeSpec, size int64) ([]ByteRange, error)
Evaluate(resource, validator, header string) (RangeDecision, error)
Settle(d RangeDecision) (Settlement, error)
Explain(resource string) string
Snapshot() ([]byte, error)
Restore(data []byte) error
Stats(resource string) ResourceStats

需要修好的行为：
1. 区间头只接受 bytes= 前缀，单区间、逗号分隔多区间、后缀 -N 与开区间 N- 四种写法都要支持，逗号后的空白忽略；空头、前缀不符或数字非法返回 ErrInvalidRange。
2. 归一负责把后缀与开区间换算成闭区间，末尾超过表示长度的截到表示末尾；起点已经不早于表示长度、凑不出任何字节时返回 ErrUnsatisfiableRange。
3. 归一后重叠或首尾相接的区间合并为并集，输出按起点升序；对外字节数一律按并集长度计，不按书写条数累加。
4. 同一区间以不同书写顺序重复出现时按并集只计一次，解释输出里也要体现这是去重后的结果。
5. 单请求区间条数以归一后的条数为准，超过该资源策略里的上限时整单拒绝并返回 ErrRangeLimit，不得截断后继续响应。
6. 单响应总字节超过配置预算时整单拒绝并返回 ErrByteBudget，拒绝结论里的总字节要写出实际并集长度。
7. 校验器与登记时不一致时返回整份表示，状态记为 full，不拆出部分区间，也不计入区间字节。
8. 表示长度未知时开区间与后缀请求一律拒绝，理由记为未知长度，不得默认放行。
9. 未登记的资源、空校验器或非正的表示长度在登记或判定阶段返回 ErrUnknownResource 或 ErrInvalidRepresentation。
10. 同一请求结论重复结算只计费一次，第二次返回已缓存且计费为零；结算缓存条目超过配置上限时按结算先后淘汰最旧。
11. 解释输出按资源、请求数、接受数、拒绝数、计费字节、结算数的固定顺序给出一行，字段名使用 requests、accepted、rejected、charged、settled，数字与统计接口一致。
12. 快照包含表示、策略、结算记录与统计，恢复后已结算的请求仍按已结算处理；载荷损坏返回 ErrBadSnapshot 且不动现有数据。

硬约束：同一资源的并发判定与结算必须按登记时的表示版本原子完成，一次判定里看到的长度、校验器与版本要来自同一代登记，不能新旧混用；结算按请求标识幂等，同一结论被并发结算时只能计费一次；表示条目数、单请求区间数、响应字节与结算缓存条目都是硬上限，不允许靠追加绕过。进程重启后表示与结算记录要能凭快照还原，已计费的请求不得二次计费。

验收：在包目录执行 go test ./...，现有十五条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```

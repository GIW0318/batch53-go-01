# batch53-go-safety-vuln2-02 / postmessage_policy_auditor

模块路径：`gsb/batch53-go-safety-vuln2-02`
包名：`task`
实现文件：`postmessage_policy_auditor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-vuln2-02` 导入实现）

## 题面

站点改版之后，客服陆续收到用户反馈：嵌入的第三方小部件能收到主站发来的登录态消息，另一个营销页把消息发给了任意来源窗口也没有被拦住；安全同学复核时还发现，关系登记表里一个形似公司域名的地址被当成了同源，某个沙箱框架的消息也被算进了主站会话。问题集中在模块 gsb/batch53-go-safety-vuln2-02 的 postmessage_policy_auditor.go，包名 task，类型 PostMessagePolicyAuditor，需要补齐关系登记、来源规范化、发送与接收两侧检查、风险判定与按站点清理。

关键方法签名保持如下：
NewPostMessagePolicyAuditor(cfg AuditConfig) *PostMessagePolicyAuditor
RegisterRelation(r Relation) error
NormalizeOrigin(raw string) (Origin, error)
NormalizeRelation(id string) (Relation, error)
CheckSender(id string, target Origin) (CheckResult, error)
CheckReceiver(id string, source Origin) (CheckResult, error)
AddMessageType(id, msgType string) error
Verdict(id string) (RiskVerdict, error)
State(id string) string
Explain(id string) string
Stats(site string) SiteStats
Snapshot() ([]byte, error)
Restore(data []byte) error
PurgeSite(site string) int

需要修好的行为：
1. 关系登记要求标识、父站点与子站点非空，任一为空返回 ErrInvalidRelation；祖先来源条数必须等于框架层级，二者不符返回 ErrBadChain。
2. 来源规范化覆盖协议、主机与端口三段：协议与主机转小写，主机末尾的点去掉，缺省端口按协议补全，显式端口保留；缺协议、缺主机或无法解析时返回 ErrInvalidOrigin。
3. 缺省端口与大小写差异按同一来源处理，规范化后三段全等才算精确匹配。
4. 只做整段比较，不做后缀包含判断，在主域名后追加字符的形似域名必须判为不同来源。
5. 不透明来源不得与普通来源互相匹配，一侧不透明而另一侧不是时判为高风险并记录不透明来源。
6. 目标来源为通配（协议字段为 *）时发送检查一律不通过并记录通配目标，目标缺失同样按不通过处理。
7. 接收检查必须校验来源，来源为空按缺失来源记录，不得视为通过。
8. 多层框架嵌套时整条祖先链的每一跳都要给出来源并逐一精确匹配，只校验直接父窗口不算完成。
9. 消息类型必须在允许清单内，未登记类型判高风险；关系条数、来源条目数与消息类型数都有上限。
10. 关系上限用尽后新关系拒绝登记并返回 ErrRelationLimit，已判定的高风险结论保留，未检查计数加一。
11. 状态按已登记、已规范化、已检查、已判定推进，未规范化不得检查，两侧未检查完不得判定。
12. 关系版本从 1 起，快照与恢复保留关系、允许清单、判定结论与版本，恢复后已判定关系的结论不重算。

硬约束：同一站点的并发检查按登记时的关系版本结算，一次检查内看到的来源与版本来自同一代登记；判定只读一次一致快照，不允许看到半新半旧的检查结果；关系、来源、消息类型与未检查条目都是硬上限，不允许靠追加绕过。进程重启后已判定结论与版本必须凭快照还原。

验收：在包目录执行 go test ./...，现有十五条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发检查与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```

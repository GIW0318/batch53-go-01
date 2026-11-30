# batch53-go-safety-vuln-03 / adcs_template_auditor

模块路径：`gsb/batch53-go-safety-vuln-03`
包名：`task`
实现文件：`adcs_template_auditor.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-vuln-03` 导入实现）

## 题面

一次红队演练里，攻击者只用普通域账号就在二十分钟内拿到域管理员证书：签发模板允许低权限组注册，主体名又完全由申请方填写，而审计平台此前只看了注册权限一项。另一份报告把同时带客户端认证与服务端认证的模板记成单一中危，漏掉了用途叠加；代理注册的授权链也没有追到最终主体，只写了中间一层。问题集中在模块 gsb/batch53-go-safety-vuln-03 的 adcs_template_auditor.go，包名 task，类型 AdcsTemplateAuditor，测试经 gsb/batch53-go-safety-vuln-03 导入。该类型需要补齐模板登记、注册权限登记、最低注册主体判定、主体名来源检查、用途扩展检查、代理注册分析与风险结论。

关键方法签名保持如下：

NewAdcsTemplateAuditor(cfg RiskConfig) *AdcsTemplateAuditor
RegisterTemplate(spec TemplateSpec) error
RegisterEnrollmentRight(templateID string, right EnrollmentRight) error
MinimumEnrollmentPrincipal(templateID string) (Principal, error)
SubjectNameSource(templateID string) (string, error)
CheckExtensions(templateID string) ([]string, error)
AnalyzeEnrollmentAgent(templateID string, chain []Principal) (AgentPath, error)
RiskVerdict(templateID string) (RiskVerdict, error)
TemplateRisks() []TemplateRisk
ExportSnapshot() ([]byte, error)
RestoreSnapshot(data []byte) error

需要修好的行为：

1. 模板标识为空白时登记拒绝并返回 ErrInvalidTemplate，被拒模板不得进入风险清单。
2. 同一模板标识重复登记按合并处理：用途扩展、管理主体与代理模板取并集，主体名来源以最后一次非空声明为准，计数只算一个模板。
3. 注册主体为空白返回 ErrInvalidPrincipal；模板不存在时返回 ErrTemplateNotFound，不得顺手建出空模板。
4. 最低注册主体只在允许注册的主体里挑：低权限主体优先，同为低权限时按名称字典序取最小；没有任何允许项时返回 ErrNoEnrollmentRight。
5. 主体名来源只接受 supplied、build_from_ad 与空值，空值归一为 none，其它取值返回 ErrInvalidSubjectSource。
6. 低权限主体可注册且主体名可由申请方提供时判为高危，并给出 low_priv_supplied_subject 一条风险。
7. 主体名由目录构建时不因低权限注册判为高危。
8. 用途扩展里客户端认证与服务端认证同时存在时两条风险都要列出，级别至少中危，不能只取其一。
9. 用途扩展按声明顺序去重，重复声明的同一扩展只保留第一次出现的位置。
10. 模板列出的管理主体可修改模板时，管理权限本身要单独计一条 manager_control 风险，不能只看注册权限；用途扩展缺失时不能默认按安全处理，要给出 missing_extensions 提示。
11. 代理注册链按调用方给出的主体顺序追踪，返回每一跳与最终主体；链长超过配置上限时返回已追到的部分并附 ErrAgentChainTooDeep，空链返回 ErrInvalidPrincipal。
12. 每模板权限条目数超过上限返回 ErrRightLimit，模板总数超过上限返回 ErrTemplateLimit；快照超过配置上限返回 ErrSnapshotTooLarge，恢复整体替换现有状态，载荷损坏返回 ErrBadSnapshot 且不动现有数据。

硬约束：模板登记、权限登记与结论生成会被多个审计协程并发调用，同一模板在一次结论里只能看到一份完整权限集合，导出快照时不得读到半合并的模板；重复登记与恢复都是全量生效或全量不生效，进程重启后模板、权限与风险级别必须原样恢复；模板数、权限条目数、授权链深度与快照大小四项都是硬上限，不允许先收下再裁剪。

验收：在包目录执行 go test ./...，现有十五条用例必须全部通过；不得修改用例、跳过或按固定输入写死结果；并发审计与重启恢复请自行构造场景核验；只做本地实现。

## 运行方式

```bash
go test ./...
```

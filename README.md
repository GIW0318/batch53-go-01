# batch53-go-safety-auth2-01 / oidc_claim_release_guard

模块路径：`gsb/batch53-go-safety-auth2-01`
包名：`task`
实现文件：`oidc_claim_release_guard.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-auth2-01` 导入实现）

## 题面

客户端授权应用这周连着出了几起投诉：一个本该只拿到邮箱的第三方应用，在身份令牌里同时看到了手机号；另一个应用在运营把声明策略收窄之后，仍然按旧版策略给用户信息端点返回了已经下线的声明；审计还发现同一用户在两个客户端拿到的对外主体标识可以直接拼在一起，看不出是同一个人。问题落在模块 gsb/batch53-go-safety-auth2-01 的 oidc_claim_release_guard.go，包名 task，类型 ClaimReleasePlanner。

关键方法签名保持如下：
NewClaimReleasePlanner(cfg PlannerConfig) *ClaimReleasePlanner
SetNow(now time.Time)
RegisterClientPolicy(spec ClientPolicySpec) error
ClientPolicy(clientID string) (ClientPolicySpec, bool)
AcceptRequest(req ClaimRequest) (RequestTicket, error)
RecordConsent(rec ConsentRecord) error
Plan(ticketID string) (ReleasePlan, error)
Explain(ticketID, claim string) (ClaimDecision, error)
Release(ticketID string) (ReleaseResult, error)
RequestState(ticketID string) (string, bool)
PurgeClient(clientID string) int
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 客户端策略登记要校验客户端标识、声明表、目标端点与授权范围；空白客户端、空声明表、空白声明名、未知目标、范围里引用未登记的声明、版本号非正一律拒绝。
2. 同一客户端再次登记时版本必须严格递增，等于或小于当前版本按过期拒绝；登记成功后新受理请求才用新版本。
3. 每个客户端的登记数有硬上限，达到上限后拒绝新客户端，不得淘汰仍被引用的策略；替换已有客户端不受限。
4. 请求受理校验标识、客户端、主体与内容；空白标识或主体、未知客户端、未知范围、未登记声明、既无范围又无声明都要拒绝，请求标识在全部请求中唯一。
5. 每个请求涉及的声明条数按去重后计，超限整单拒绝，不得先登记再裁剪。
6. 同意记录校验标识、客户端、主体、声明集合与有效期；未登记声明、有效期不晚于授予时刻、标识重复都拒绝。
7. 生成计划按当前时刻判断同意是否失效，失效等同未同意；必需声明缺少同意时整单拒绝且一条都不释放，可选声明缺少同意时只从计划里省略并列入 Omitted。
8. 计划按声明目标分别列出身份令牌侧与用户信息端点侧的声明，顺序稳定；解释返回单条声明的目标、依据、必需性与放行结论，未在请求范围内的声明报错。
9. 同一声明同时经授权范围与声明参数提出时按一处计入，归属记为两处合并，是否必需取更严格的一处，不得重复释放或要求两份同意。
10. 已受理请求固定受理时的策略版本与首次解释，之后新增同意、替换策略都不得改写结论；重复释放返回原结果并标记重放，不重复计数。
11. 客户端策略收窄后，仍在有效期内的既有同意是否继续释放对应声明，按受理时固定的策略版本结算，不受后续收窄影响。
12. 按客户端清理只清该客户端的策略、同意与请求并返回请求条数；快照保留策略版本、同意有效期与释放结论，恢复后一致，载荷损坏不得破坏现有状态。

硬性约束：同一请求的受理与释放在同一临界区完成，同一请求标识的并发受理只能成功一次，并发释放只能产生一次真实计数；策略热替换期间在途请求按受理时的版本结算，不得读到半份策略；三类登记数都是硬上限，不能靠无限追加绕过。

成对主体标识在客户端迁移前后必须不可关联，但审计仍要能按内部主体回溯到具体请求。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发受理、并发释放与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

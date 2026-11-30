# batch53-go-safety-auth2-05 / mfa_enforcement_policy

模块路径：`gsb/batch53-go-safety-auth2-05`
包名：`task`
实现文件：`mfa_enforcement_policy.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-auth2-05` 导入实现）

## 题面

公司把多因素认证按租户开关之后，服务台这周接到三类投诉：一位用户在宽限期内补绑认证器，第二天换手机删掉认证器，系统还让他继续用宽限，一周后才强制；另一家租户把策略从强制改回可选，已经进入强制的员工仍然每天被拦一次；还有一次管理员的临时豁免刚好在凌晨到期，同一秒的登录既收到豁免提示又被要求登记，值班同学无法解释。问题落在模块 gsb/batch53-go-safety-auth2-05 的 mfa_enforcement_policy.go，包名 task，类型 MfaEnforcementPolicy。

关键方法签名保持如下：
NewMfaEnforcementPolicy(cfg PolicyConfig) *MfaEnforcementPolicy
SetNow(now time.Time)
SetTenantPolicy(tenant string, spec TenantPolicy) error
PolicyHistory(tenant string) []PolicyVersionInfo
EnrollFactor(userID, factorID string) error
RemoveFactor(userID, factorID string) error
Factors(userID string) []string
EvaluateLogin(attempt LoginAttempt) (MfaDecision, error)
GrantExemption(userID, tenant, reason string, ttl time.Duration) (Exemption, error)
RevokeExemption(userID, tenant string) error
Status(userID, tenant string) (UserStatus, bool)
Stats(tenant string) TenantStats
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 租户策略设置校验租户、角色列表与宽限期；空白租户、空白角色、重复角色、负宽限期都拒绝；宽限为零用默认宽限；每次设置推进版本并记录要求与宽限期，每租户只保留最近若干版本，超出淘汰最旧，版本号不回退。
2. 因子登记校验用户与因子标识，重复登记同一因子按幂等处理且不产生重复条目；移除未登记因子报错。
3. 登录评估校验登录标识、租户、用户与角色；未设置策略的租户与空白字段都报错。
4. 租户策略为可选时直接放行，不建立宽限记录；策略强制但登录角色不在要求角色列表内时同样放行；用户已有至少一个登记因子时判定为已满足，不进入宽限也不消耗豁免。
5. 用户没有登记因子时，首次评估触发宽限，宽限截止时刻在首次触发时一次算定；重复登录只沿用原截止时刻，不得延长也不能缩短。
6. 截止时刻之后仍未登记因子的登录进入强制登记，返回明确状态与原因。
7. 宽限期内补登记成功立即视为已满足，剩余宽限作废，此后移除因子直接进入强制且不重新计时。
8. 租户内有效豁免在登录时优先于宽限，返回豁免到期时刻；豁免到期时刻不晚于登录时刻即不再豁免，按到期后路径重新判定。
9. 豁免授予校验租户存在、原因非空与有效期为正；每租户有效豁免条数有硬上限，超限拒绝新豁免并保留仍在生效的记录，同一用户同一租户重复授予按刷新处理。
10. 租户策略回退到可选时，已处于强制或宽限的用户在下一次评估按新版本直接放行，首次触发记录保留但不再生效；再次转回强制时沿用原触发时刻，不重新给宽限。
11. 状态查询返回最近一次评估留下的状态，未评估过返回不存在；按租户统计当前处于强制、宽限、已满足与豁免的用户数，同一用户只计一次。
12. 快照要还原策略版本与历史、因子、宽限截止时刻与豁免到期时间，恢复后判定一致；载荷损坏不得破坏现有状态。

硬性约束：同一用户的登录评估、因子登记与豁免变更在同一临界区完成，同一用户的并发登录只能建立一条宽限记录，所有人拿到的截止时刻一致；宽限截止与豁免到期都是绝对时刻，只能按首次触发或授予时结算；每租户豁免条数与策略版本保留数都是硬上限。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发登录、策略回退与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

# batch53-go-safety-auth2-03 / acr_assurance_mapper

模块路径：`gsb/batch53-go-safety-auth2-03`
包名：`task`
实现文件：`acr_assurance_mapper.go`
用例目录：`tests/`（`package task`，经 `gsb/batch53-go-safety-auth2-03` 导入实现）

## 题面

合作方的单点登录对接连着出了三起无法解释的判定：同一条断言在甲方的映射表里被算成高等级，换了签发方却还沿用上一家的映射；用户只做了一个口令认证，却因为断言里列了三种方法被判成满足强保证；还有一次断言里的认证时刻刚好跨过最大时长，系统一边说超时一边又放行，审计给不出确定结论。问题落在模块 gsb/batch53-go-safety-auth2-03 的 acr_assurance_mapper.go，包名 task，类型 AcrAssuranceMapper。

关键方法签名保持如下：
NewAcrAssuranceMapper(cfg MapperConfig) *AcrAssuranceMapper
SetNow(now time.Time)
RegisterIssuer(spec IssuerSpec) error
PutMapping(issuer, acr string, level AssuranceLevel) error
SetDefaultLevel(issuer string, level AssuranceLevel) error
Mappings(issuer string) (IssuerInfo, bool)
AcceptRequest(req AuthRequest) (RequestTicket, error)
MethodStrength(methods []string) (int, error)
WithinMaxAge(authTime, now time.Time, maxAge time.Duration) (bool, error)
Evaluate(ticketID string, assertion Assertion) (AssuranceDecision, error)
Explain(ticketID string) (string, error)
Stats(issuer string) (IssuerStats, error)
Snapshot() ([]byte, error)
Restore(data []byte) error

需要修好的行为：
1. 签发方登记校验标识、映射表与默认等级；空白签发方、空映射表、空白认证上下文、非法等级、重复签发方都拒绝，签发方数量有上限。
2. 映射登记校验签发方存在与等级合法；同一认证上下文重复登记按替换处理并推进映射版本，新增条目超过每签发方上限时拒绝且不推进版本。
3. 请求受理校验请求标识、签发方、主体、请求的认证上下文与最大认证时长；未知签发方、未登记上下文、负时长都拒绝，请求标识全局唯一并有条数上限。
4. 受理时把请求的认证上下文换算成本地保证等级并固定该签发方的映射版本，之后映射替换不影响这次请求。
5. 认证方法折算返回单个方法能支撑的最高等级，空白方法列表与未知方法都报错；等级只能由单个方法支撑，不因为方法数量叠加。
6. 评估先核对断言与请求的签发方、主体一致，不一致直接拒绝并给出原因。
7. 断言里的认证上下文未登记时不得默认成最高等级；签发方登记了默认等级就落到默认等级，没有默认等级按未知上下文拒绝。
8. 断言折算出的等级低于请求等级时拒绝；等级足够但没有任何方法能支撑该等级时同样拒绝并给出方法不足的原因。
9. 最大认证时长检查要算上配置的时钟偏差；超过最大时长加偏差时结论为需要重新认证，不得直接放行也不得直接拒绝。
10. 同一请求重复评估返回同一结论且只统计一次；并发评估同一请求只能结算一次。
11. 按签发方统计请求数、已评估数、满足数、拒绝数与需重认证数，未知签发方报错。
12. 快照要保留映射条目、映射版本、请求、结论与统计，恢复后按原版本评估；载荷损坏或超限不得破坏现有状态。

硬性约束：受理与评估必须在同一临界区完成，同一请求的并发评估只能产生一次统计；映射热替换时在途请求按受理时的版本结算，不得读到半份映射表；三类数量都是硬上限，超限拒绝新条目并保留在用条目。

断言同时声明多个认证方法但只有一个强因子时，等级按最强的单个方法计；未知认证上下文取值只有在签发方登记了默认等级时才落默认，否则按未知拒绝；最大认证时长与时钟偏差同时存在时，先按偏差放宽再比较，恰好等于上限按有效处理。

验收：在包目录执行 go test ./...，现有十五个用例必须全部通过；不得修改用例、跳过或按固定输入写死；并发评估、映射热替换与快照恢复请自行构造场景核验，只做本地实现。

## 运行方式

```bash
go test ./...
```

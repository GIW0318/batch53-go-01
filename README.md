# batch53-go-safety-other-02

## 题面

一家跨境支付机构在凌晨发现客户数据被拖库，法务和合规同时拉起通知流程，第一周就暴露出三类问题：同一批受影响客户在两个辖区都收到了通知，报表却把这批人算了两遍，导致对外披露的人数翻倍；某辖区的通知窗口碰上当地假日，系统按自然日算出来的截止时刻早了整整一天，通知发出时已经逾期；还有一个辖区申请了监管豁免，豁免期结束后系统把这段豁免整段扣除，本该到期的通知被推后，逾期清单里再也看不到。请补齐模块 gsb/batch53-go-safety-other-02 的 breach_notice_clock.go，类型为 BreachNoticeClock，把事件知情时点、辖区时限、受影响主体去重、豁免和通知记录做成一本可核对的时钟账。

需要落地的公开能力：NewBreachNoticeClock(ClockConfig) *BreachNoticeClock；RegisterEvent(BreachEvent) error；RegisterJurisdiction(JurisdictionRule) error；Deadline(eventID, jurisdiction string) (time.Time, error)；RegisterSubject(eventID, subjectID string, jurisdictions []string) (int, error)；AffectedCount(eventID string) (int, error)；RequestExemption(eventID, jurisdiction, basis string, expiresAt time.Time) error；RecordNotice(eventID, jurisdiction string, at time.Time) error；Status(eventID, jurisdiction string, at time.Time) (NoticeStatus, bool)；Overdue(now time.Time) ([]NoticeStatus, error)；Escalate(eventID string, at time.Time) error；Snapshot() ([]byte, error) 与 Restore([]byte) error。

边界与故障口径如下：

1. 事件登记：事件号去空白后非空、知情时点非零才可登记；重复事件号返回 ErrEventExists，后续接口遇到未知事件返回 ErrEventNotFound。
2. 辖区规则：辖区号非空、时限为正、节假日按 YYYY-MM-DD 校验；重复辖区返回 ErrRuleExists，辖区数超过 MaxJurisdictions 返回 ErrJurisdictionLimit，各项上限配置为 0 表示不启用该上限。
3. 截止时刻按知情时点加辖区时限计算；若落点日期在该辖区的节假日表里，按日顺延并保留原时刻，各辖区互不影响。
4. 受影响主体登记必须带主体号和至少一个已登记辖区，否则返回 ErrInvalidSubject 或 ErrUnknownJurisdiction；同一主体在同一事件里只计一次受影响人数。
5. 同一主体在多个辖区出现时，人数只计一次，但每个辖区各自计时、各自维护通知状态；主体数超过 MaxSubjects 返回 ErrSubjectLimit。
6. 豁免必须写清依据并给出晚于知情时点的到期时间，依据为空返回 ErrExemptionBasis，时间不合法返回 ErrInvalidExemption；同一事件同一辖区只能有一条有效豁免，重复申请返回 ErrExemptionExists。
7. 豁免有效期内该辖区状态为 exempt 且不进入逾期清单；豁免到期后时钟继续按原截止时刻走，不扣除豁免期。
8. 通知记录：在截止时刻之前记录为 on_time，之后记录为 late；重复记录返回 ErrNoticeExists，通知条数超过 MaxNotices 返回 ErrNoticeLimit，记录时间早于知情时点返回 ErrInvalidNotice。
9. 逾期清单只列未通知、无有效豁免且已过截止时刻的辖区，按截止时刻升序，相同时按辖区号升序。
10. 事件升级不重算任何辖区的截止时刻，升级后补记的通知仍按原截止时刻判定，已经逾期的不得回填为按时。
11. 快照导出辖区规则、事件、受影响主体、豁免、通知与升级状态，恢复后去重人数、各辖区截止时刻和状态一致；快照超过 MaxSnapshotBytes 返回 ErrSnapshotTooLarge，损坏载荷返回 ErrBadSnapshot。

硬约束：多辖区时钟与通知记录可能并发更新，同一事件同一辖区的状态只能有一个最终值；进程重启后凭快照恢复，恢复前后的去重人数、截止时刻、豁免和通知状态必须逐项一致；辖区数、受影响主体数、通知条数和快照大小都是硬上限，超限一律报错，不得静默淘汰已有记录。

验收口径：go test ./... 的 15 条用例必须全部通过，测试文件不得改动、不得跳过、不得按固定输入写死返回值；并发通知与重启恢复要自行构造场景验证；只做本地实现。

## 模块信息

- 模块路径：`gsb/batch53-go-safety-other-02`
- 包名：`task`
- 源文件：`breach_notice_clock.go`
- 测试文件：`tests/test_breach_notice_clock_test.go`

## 运行方式

在模块根目录执行：

```bash
go test ./...
```

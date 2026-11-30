# batch53-go-safety-other-04

## 题面

一家支付清算机构的对账文件要带上卡号前缀与商户编号，上线保形加密之后，财务和风控同时报障：同一批标识符加密后长度变短，落库时被截断，对账再也对不上；一位租户改了调优参数，历史密文突然解不出来，回滚参数后又轮到新数据解错；还有一次运维把字母表从纯数字扩展到数字加字母，旧密文全部报字符越界，只能人工比对。请补齐模块 gsb/batch53-go-safety-other-04 的 format_preserving_cipher.go，类型为 FormatPreservingCipher，把字母表、长度约束、调优、密钥代和域大小做成一套可运维的保形加解密能力。

需要落地的公开能力：NewFormatPreservingCipher(CipherConfig) *FormatPreservingCipher；RegisterAlphabet(name, chars string) error；ExtendAlphabet(name, chars string) error；DomainSize(name string, length int) (int, error)；Encrypt(alphabetName, plaintext string, tweak Tweak) (string, error)；Decrypt(alphabetName, ciphertext string, tweak Tweak) (string, error)；RotateKey() (int, error)；SetTweak(tenant, value string) error；KeyGeneration() int；CipherRecordFor(ciphertext string) (CipherRecord, bool)；Snapshot() ([]byte, error) 与 Restore([]byte) error。

边界与故障口径如下：

1. 字母表登记：名称非空、字符至少两个且互不重复、不得含空白；不合法返回 ErrInvalidAlphabet，重名返回 ErrAlphabetExists，字母表数超过 MaxAlphabets 返回 ErrAlphabetLimit，各项上限配置为 0 表示不启用该上限。
2. 输入必须逐字符落在字母表内，越界字符返回 ErrInvalidInput；输入长度必须在 MinLength 与 MaxLength 之间，超界返回 ErrLengthOutOfRange，不得截断或补齐。
3. 域大小由字母表规模与输入长度决定；域大小低于 MinDomainSize 时拒绝加解密并返回 ErrDomainTooSmall，不得通过缩短长度或降低取值空间来放行。
4. 密文与明文等长且只含同一字母表的字符；同一明文、同一调优、同一密钥代必须得到同一密文，解密必须还原原文。
5. 调优按租户保存默认值；调优参数为空时按该租户默认值处理，解密必须使用加密时记录的调优，之后修改默认值不能让旧密文解错。
6. 密钥代从 1 起递增，轮换返回新代；旧密文始终按加密时的代解释并解出原文，新加密使用当前代；代数超过 MaxGenerations 返回 ErrGenerationLimit。
7. 字母表扩展只能追加新字符，重复字符返回 ErrInvalidAlphabet；字母表版本从 1 起递增，扩展后旧密文仍按加密时的字母表版本解出，新输入按最新版本处理。
8. 未知字母表返回 ErrAlphabetNotFound；域大小查询的长度非正返回 ErrInvalidInput；密文查不到生产记录时返回 ErrCiphertextNotFound。
9. 并发加解密不得混用密钥代：轮换与加解密并发时，单次调用要么完整使用旧代要么完整使用新代，不能一半旧一半新。
10. 快照导出字母表各版本、当前密钥代、租户默认调优与密文生产记录；恢复后旧密文仍可解出，域大小与代数一致。
11. 快照超过 MaxSnapshotBytes 返回 ErrSnapshotTooLarge，损坏载荷返回 ErrBadSnapshot；单次输入长度、字母表数与代数都是硬上限，不得静默放宽。

硬约束：轮换密钥与加解密可能并发发生，同一密文的生产代与解密代必须一致；进程重启后凭快照恢复，恢复前后的字母表版本、密钥代、默认调优和密文记录必须逐项一致；字母表数、输入长度、密钥代数和快照大小都是硬上限，超限一律报错，不得静默降级。

验收口径：go test ./... 的 15 条用例必须全部通过，测试文件不得改动、不得跳过、不得按固定输入写死返回值；并发轮换与重启恢复要自行构造场景验证；只做本地实现。

## 模块信息

- 模块路径：`gsb/batch53-go-safety-other-04`
- 包名：`task`
- 源文件：`format_preserving_cipher.go`
- 测试文件：`tests/test_format_preserving_cipher_test.go`

## 运行方式

在模块根目录执行：

```bash
go test ./...
```

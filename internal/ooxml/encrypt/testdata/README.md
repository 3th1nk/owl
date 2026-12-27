# Encrypted OOXML fixtures

Password-protected OOXML packages used by the decrypt tests, taken from the
[msoffcrypto-tool](https://github.com/nolze/msoffcrypto-tool) test suite
(MIT license). Password for every `_password` file: `Password1234_`. The
`example.*` / `ecma376standard_password_plain.docx` files are the known
plaintexts the decrypt output must match byte for byte.

| File | Scheme |
|---|---|
| `example_password.xlsx` / `.docx` | agile (SHA-512, AES-256, Office 2010+ default) |
| `ecma376agile_sha1_password.xlsx` | agile with SHA-1 |
| `ecma376standard_password.docx` | ECMA-376 standard encryption (AES-128) |

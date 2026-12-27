# Encrypted XLS fixtures

Password-protected Excel 97-2003 workbooks used by the legacy decryption
tests, taken from the [msoffcrypto-tool](https://github.com/nolze/msoffcrypto-tool)
test suite (MIT license). The `rc4cryptoapi` pair exercises RC4 CryptoAPI
(FilePass 4.2, SHA-1 key derivation) and the `xor` pair the XOR obfuscation;
each encrypted file has a plaintext twin whose parsed output must match byte
for byte. Passwords: `Password1234_` (rc4cryptoapi), `123456789012345` (xor).

# POI XLSB corpus

Eleven Excel Binary Workbooks from the [Apache POI](https://github.com/apache/poi)
test suite (`test-data/spreadsheet`, Apache-2.0), the authoritative sample set
for the BIFF12 reader (POI's own XSSFB parser asserts value semantics against
them). `protected_passtika.xlsb` is agile-encrypted (MS-OFFCRYPTO 4.4) with the
password `tika` and must decrypt and parse like the plain files. The
`bug66682.xlsb` file encodes POI bug #66682: literal and formula cells must
produce identical formatted values (bools, numbers, strings, error codes).

package valuefile

// ValueOverhead is the most bytes beyond the record of a value and its key
// that a value file of the Writer holds for one value: its entry in the
// table. The record is the value and the checksum of each of its chunks.
const ValueOverhead = tableEntrySize

// FileOverhead is the bytes that a value file holds once: the fixed part of
// the table, the properties, and the tail. So a value file has at most the
// records and the keys of its values, ValueOverhead for each value, and
// FileOverhead bytes.
const FileOverhead = tableHeadSize + propsFixedSize + TailSize

package model

// CreditScale 是积分的内部微积分单位：1 积分 = 1_000_000 微积分。
// 它属于账务数据口径，放在 model 供 app 与 domain 模块共用。
const CreditScale int64 = 1_000_000

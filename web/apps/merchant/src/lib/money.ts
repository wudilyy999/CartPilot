/**
 * 商家输入的金额（元）转为接口使用的分。只做单位换算，不做任何金额计算；
 * 展示一律使用服务端返回的分（Price / formatCents）。
 */
export const toCents = (yuan: number) => Math.round(yuan * 100)

/** 编辑已有金额时把服务端的分换成输入框里的元。 */
export const toYuanInput = (cents: number) => cents / 100

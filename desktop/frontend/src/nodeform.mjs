/**
 * 编辑对话框的「运行时字段」剥离规则。
 *
 * 【这个文件为什么存在】出过一次"测速结果传染"的 bug：
 * 主人测了 A 节点（真连接 396ms / 3.78MB/s），接着去改 B 的端口跳跃间隔，
 * 一保存 B 的「延迟」「速度」两列就变成了 396 和 3.78 —— 再改 C 又传染给 C。
 *
 * 机理是两件事叠在一起：
 *   1. 对话框复位用 `Object.assign(form, blankForm())`，而 blankForm 里**没有**
 *      realMs / speedMBps 这些字段 → 上一个节点带进来的键既不被覆盖也不被删除，
 *      就粘在表单上；
 *   2. 保存时把整份 form 深拷贝回传，后端 UpdateNode 当时又不保留测试结果族，
 *      于是这些残留值被原样写给当前节点。
 *
 * 所以这里给出两层里的第一层：**发送前就把测试结果族摘掉**。
 * 它们是测试链路（updateTest）独占写的，编辑表单根本不该有发言权。
 *
 * 为什么不是"清空成 0"：那样会与"真的测出 0ms/0MBps"混在一起，而且一旦哪天
 * 后端放开保留逻辑，0 就变成一次静默的清空。**摘掉键**比"写零值"语义更干净。
 * 后端另有同向的保留（internal/app/nodes.go 的 UpdateNode），两层各拦一道。
 */

/** 测试结果一族：数值、时间戳、三态判定与无效判定，缺一个都会让"保存"变成静默改写。 */
export const RUNTIME_TEST_FIELDS = [
  'latencyKind',
  'latencyMs',
  'realMs',
  'speedMBps',
  'latencyAt',
  'latencyFailed',
  'speedAt',
  'speedFailed',
  'testFailed',
  'testedAt',
  'testedAddr',
]

/**
 * 摘掉运行时字段，返回**新对象**（不改入参：传进来的可能是 store 里的行）。
 *
 * @param {object} node 表单/节点对象
 * @returns {object} 去掉测试结果族之后的对象
 */
export function stripRuntimeFields(node) {
  if (!node || typeof node !== 'object') return node
  const out = { ...node }
  for (const key of RUNTIME_TEST_FIELDS) delete out[key]
  return out
}

const CREATE_OWNED_FIELDS = [
  'id', 'active', 'createdAt', 'lastUsed', 'statsDay', 'upBytes', 'downBytes',
  'subId', 'subOrder', 'subMissing', 'nameFromSub',
  'editToken', 'targetGroup', 'confirmUnassign',
]

// A new record must not inherit identity or lifecycle state from its source.
export function prepareNewNode(node) {
  const out = stripRuntimeFields(node)
  if (!out || typeof out !== 'object') return out
  for (const key of CREATE_OWNED_FIELDS) delete out[key]
  return out
}

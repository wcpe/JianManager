/** 与实例路由使用的权限节点一致，按钮、下拉和右键菜单共用。 */
export function instanceActionAccess(has: (node: string) => boolean) {
  const operate = has('instance.operate')
  const write = has('instance.write')
  const create = has('instance.create')
  return {
    start: operate, restart: operate, stop: operate, kill: operate, adopt: operate,
    rebuild: operate && (create || has('node.manage')),
    tags: write, editConfig: write, limits: write, proxy: has('network.manage'),
    clone: create, delete: has('instance.delete'), create, operate, write,
    terminal: has('terminal.access'), files: has('file.read'),
  }
}
export type InstanceActionAccess = ReturnType<typeof instanceActionAccess>

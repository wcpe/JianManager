/**
 * 目录选择用到的两个非标准 `<input type="file">` 属性类型补充。
 *
 * 规范只收录了 `webkitdirectory`，且它是经 `@types/react` 逐步放宽才进入类型声明的：
 * 19.2.x 里这两个属性都缺，19.3.x 起补上了 `webkitdirectory` 但仍无 `directory`。
 * 因此调用点无法用单一 `@ts-expect-error` 同时覆盖两个版本——旧版本下该指令有效，
 * 新版本下 `webkitdirectory` 已合法，指令就变成「多余指令」而报 TS2578。
 *
 * 这里统一补声明，调用点即可两者都写，且不依赖 `@ts-expect-error` 的版本差异。
 * 独立成文件是因为模块增强必须位于模块作用域，而 vite-env.d.ts 需要保持全局声明
 * （`__APP_VERSION__`、`ImportMetaEnv`）——两者放在一起会让全局声明失效。
 */
import type {} from 'react'

declare module 'react' {
  // T 必须保留：接口增强要与 @types/react 的同名声明逐字匹配，否则合并失效。
  // eslint-disable-next-line @typescript-eslint/no-unused-vars
  interface InputHTMLAttributes<T> {
    /** 目录选择（非标准，浏览器普遍支持）：等价于 webkitdirectory。 */
    directory?: string
    /** 目录选择（各浏览器实现的历史属性名）。 */
    webkitdirectory?: string
  }
}

import { defineConfig } from 'eslint/config'
import { reactBase } from '@jianmanager/eslint-config'

// 只检查解析后的模块引用和字符串节点。注释、测试色样、文档示例都不参与。
const designLibs = new Set([
  'brush', 'chart-a11y', 'chart-drilldown', 'chart-hover', 'color-contrast', 'combobox',
  'focus-ring', 'interaction-overlay', 'monitor-metrics', 'motion-tokens', 'stat-card',
  'theme', 'threshold', 'tone', 'utils',
])

const designBoundary = {
  create(context) {
    const hex = /#(?:[0-9a-f]{6}|[0-9a-f]{3})\b/i
    const palette = /\b(?:bg|text|border|ring|fill|stroke)-(?:red|blue|green|yellow|gray|slate|zinc|orange|purple|pink|indigo|amber|cyan|emerald|rose|violet|fuchsia|lime|teal|sky|stone|neutral)-\d{2,3}\b/
    const checkColor = (node, text) => {
      if (typeof text === 'string' && (hex.test(text) || palette.test(text))) {
        context.report({ node, message: '请使用主题语义颜色，避免固定色值或原生调色板。' })
      }
    }

    return {
      Program(node) {
        const relative = context.filename.replaceAll('\\', '/').split('/src/').at(-1)
        const [dir, module] = relative.split('/')
        if (relative.startsWith('components/views/') ||
            (dir === 'lib' && !designLibs.has(module.split('.')[0]))) {
          context.report({ node, message: '业务视图和领域模块应放在应用内，设计模块请登记准入清单。' })
        }
      },
      Literal: (node) => checkColor(node, node.value),
      TemplateElement: (node) => checkColor(node, node.value.cooked),
    }
  },
}

export default defineConfig([
  reactBase,
  // 两个原语按现有公共 API 一同导出上下文、Hook 或变体。
  {
    files: ['src/components/SizeProvider.tsx', 'src/components/spinner.tsx'],
    rules: {
      'react-refresh/only-export-components': ['error', {
        allowExportNames: ['SizeContext', 'useDensity', 'spinnerVariants'],
      }],
    },
  },
  {
    files: ['src/**/*.{ts,tsx}'],
    ignores: ['src/**/*.test.{ts,tsx}', 'src/test/**'],
    plugins: { design: { rules: { boundary: designBoundary } } },
    rules: {
      'design/boundary': 'error',
      'no-restricted-imports': ['error', {
        patterns: [{
          group: ['react-router', 'react-router-dom', '@tanstack/react-query', 'sonner', '@/**', '../../../**'],
          message: '组件库只依赖设计系统，路由、数据和通知由应用负责。',
        }],
      }],
    },
  },
])

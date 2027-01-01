type Line = { kind: 'same' | 'plus' | 'minus'; text: string; number: number }
export function diffLines(before: string, after: string) {
  const a = before ? before.split('\n') : []
  const b = after ? after.split('\n') : []
  const lines: Line[] = []
  // Use a bounded LCS, trimming common edges before allocating the matrix.
  let head = 0, tail = 0
  while (head < Math.min(a.length, b.length) && a[head] === b[head]) head++
  while (head + tail < Math.min(a.length, b.length) && a.at(-tail - 1) === b.at(-tail - 1)) tail++
  const m = a.length - head - tail, n = b.length - head - tail
  const matrix = (m + 1) * (n + 1) <= 800_000 ? new Uint32Array((m + 1) * (n + 1)) : null
  const at = (i: number, j: number) => i * (n + 1) + j
  if (matrix) {
    for (let i = m - 1; i >= 0; i--) for (let j = n - 1; j >= 0; j--) {
      matrix[at(i, j)] = a[head + i] === b[head + j] ? matrix[at(i + 1, j + 1)]! + 1
        : Math.max(matrix[at(i + 1, j)]!, matrix[at(i, j + 1)]!)
    }
  }
  for (let i = 0; i < head; i++) lines.push({ kind: 'same', text: a[i]!, number: i + 1 })
  let i = 0, j = 0
  while (i < m || j < n) {
    if (i < m && j < n && a[i + head] === b[j + head]) {
      lines.push({ kind: 'same', text: a[head + i++]!, number: head + ++j })
    } else if (i < m && (!matrix || j === n || matrix[at(i + 1, j)]! >= matrix[at(i, j + 1)]!)) {
      lines.push({ kind: 'minus', text: a[head + i]!, number: head + ++i })
    } else lines.push({ kind: 'plus', text: b[head + j]!, number: head + ++j })
  }
  for (let k = b.length - tail; k < b.length; k++) lines.push({ kind: 'same', text: b[k]!, number: k + 1 })
  return lines
}

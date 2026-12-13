export function findProtectedCodeRanges(src: string): Array<[number, number]> {
  const ranges: Array<[number, number]> = []
  let offset = 0
  let fenceChar = ''
  let fenceLen = 0
  let fenceStart = -1

  const lines = src.split('\n')
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const lineEnd = offset + line.length
    const trimmed = line.trim()

    if (fenceChar) {
      const closeMatch = /^(`{3,}|~{3,})\s*$/.exec(trimmed)
      if (closeMatch && closeMatch[1][0] === fenceChar && closeMatch[1].length >= fenceLen) {
        ranges.push([fenceStart, lineEnd])
        fenceChar = ''
        fenceLen = 0
        fenceStart = -1
      }
    } else {
      const openMatch = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(line)
      if (openMatch && !(openMatch[1][0] === '`' && openMatch[2].includes('`'))) {
        fenceChar = openMatch[1][0]
        fenceLen = openMatch[1].length
        fenceStart = offset
      } else {
        let j = 0
        while (j < line.length) {
          if (line[j] !== '`') {
            j++
            continue
          }
          let tickLen = 1
          while (j + tickLen < line.length && line[j + tickLen] === '`') tickLen++
          const needle = '`'.repeat(tickLen)
          let closeIdx = line.indexOf(needle, j + tickLen)
          while (
            closeIdx >= 0 &&
            (line[closeIdx - 1] === '`' || line[closeIdx + tickLen] === '`')
          ) {
            closeIdx = line.indexOf(needle, closeIdx + 1)
          }
          if (closeIdx >= 0) {
            ranges.push([offset + j, offset + closeIdx + tickLen])
            j = closeIdx + tickLen
          } else {
            j += tickLen
          }
        }
      }
    }
    offset = lineEnd + 1
  }

  if (fenceChar && fenceStart >= 0) {
    ranges.push([fenceStart, src.length])
  }
  return ranges
}

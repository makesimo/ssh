function escapeHtml(raw: string): string {
  return raw
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&#39;')
}

function safeUrl(raw: string): string {
  const trimmed = raw.trim()
  if (/^(https?:|mailto:|#)/i.test(trimmed)) return escapeHtml(trimmed)
  return '#'
}

function renderInlineMarkdown(line: string): string {
  const codeSpans: string[] = []
  // Protect inline code spans before applying emphasis/links so characters like * or _ inside code stay literal.
  let s = line.replace(/`([^`]+)`/g, (_m, code) => {
    const idx = codeSpans.push(`<code>${escapeHtml(code)}</code>`) - 1
    return `\uE000CODE${idx}\uE001`
  })
  s = escapeHtml(s)
  s = s.replace(/\[([^\]]+)\]\(([^)]+)\)/g, (_m, label, url) => `<a href="${safeUrl(url)}" target="_blank" rel="noopener noreferrer">${label}</a>`)
  s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
  s = s.replace(/\*([^*]+)\*/g, '<em>$1</em>')
  s = s.replace(/~~([^~]+)~~/g, '<del>$1</del>')
  s = s.replace(/\uE000CODE(\d+)\uE001/g, (_m, idx) => codeSpans[Number(idx)] ?? '')
  return s
}

export function renderMarkdown(src: string): string {
  if (!src) return ''
  const lines = src.replace(/\r\n/g, '\n').split('\n')
  const out: string[] = []
  let inCode = false
  let codeLang = ''
  let codeLines: string[] = []
  let inList: 'ul' | 'ol' | '' = ''

  const closeList = () => {
    if (inList) {
      out.push(`</${inList}>`)
      inList = ''
    }
  }

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const trimmedStart = line.trimStart()
    if (trimmedStart.startsWith('```')) {
      closeList()
      if (!inCode) {
        inCode = true
        codeLang = trimmedStart.slice(3).trim().replace(/[^A-Za-z0-9_+-]/g, '')
        codeLines = []
      } else {
        const cls = codeLang ? ` class="language-${codeLang}"` : ''
        out.push(`<pre><code${cls}>${escapeHtml(codeLines.join('\n'))}</code></pre>`)
        inCode = false
        codeLang = ''
      }
      continue
    }
    if (inCode) {
      codeLines.push(line)
      continue
    }
    if (!line.trim()) {
      closeList()
      continue
    }

    // GFM Markdown table
    if (
      line.includes('|') &&
      i + 1 < lines.length &&
      /^\s*\|?[\s:-]+\|[\s|:-]*$/.test(lines[i + 1])
    ) {
      closeList()
      const splitCells = (row: string) =>
        row
          .trim()
          .replace(/^\|/, '')
          .replace(/\|$/, '')
          .split('|')
          .map(c => c.trim())
      const headers = splitCells(line)
      i += 2
      const rows: string[][] = []
      while (i < lines.length && lines[i].includes('|') && lines[i].trim()) {
        rows.push(splitCells(lines[i]))
        i++
      }
      i--
      out.push(
        `<div class="md-table-wrap"><table><thead><tr>${headers.map(h => `<th>${renderInlineMarkdown(h)}</th>`).join('')}</tr></thead><tbody>${rows
          .map(r => `<tr>${headers.map((_, idx) => `<td>${renderInlineMarkdown(r[idx] || '')}</td>`).join('')}</tr>`)
          .join('')}</tbody></table></div>`,
      )
      continue
    }

    const heading = line.match(/^(#{1,6})\s+(.+)$/)
    if (heading) {
      closeList()
      const level = heading[1].length
      out.push(`<h${level}>${renderInlineMarkdown(heading[2])}</h${level}>`)
      continue
    }

    if (/^(\*\*\*|---|___)\s*$/.test(line.trim())) {
      closeList()
      out.push('<hr />')
      continue
    }

    const quote = line.match(/^>\s?(.*)$/)
    if (quote) {
      closeList()
      out.push(`<blockquote>${renderInlineMarkdown(quote[1])}</blockquote>`)
      continue
    }

    const ul = line.match(/^\s*[-*+]\s+(.+)$/)
    if (ul) {
      if (inList !== 'ul') {
        closeList()
        inList = 'ul'
        out.push('<ul>')
      }
      out.push(`<li>${renderInlineMarkdown(ul[1])}</li>`)
      continue
    }

    const ol = line.match(/^\s*\d+\.\s+(.+)$/)
    if (ol) {
      if (inList !== 'ol') {
        closeList()
        inList = 'ol'
        out.push('<ol>')
      }
      out.push(`<li>${renderInlineMarkdown(ol[1])}</li>`)
      continue
    }

    closeList()
    out.push(`<p>${renderInlineMarkdown(line)}</p>`)
  }

  if (inCode) {
    const cls = codeLang ? ` class="language-${codeLang}"` : ''
    out.push(`<pre><code${cls}>${escapeHtml(codeLines.join('\n'))}</code></pre>`)
  }
  closeList()
  return out.join('\n')
}

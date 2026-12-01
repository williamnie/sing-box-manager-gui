export function formatJSON(value: string): string {
  JSON.parse(value);
  // Preserve the original tokens, including numbers outside JavaScript's safe integer range.
  const tokens = value.match(/"(?:[^"\\]|\\.)*"|[{}[\],:]|[^\s"{}[\],:]+/g) ?? [];
  let depth = 0;
  const newline = () => `\n${'  '.repeat(depth)}`;

  return tokens.map((token, index) => {
    switch (token) {
      case '{':
      case '[':
        depth++;
        return token + (tokens[index + 1] === '}' || tokens[index + 1] === ']' ? '' : newline());
      case '}':
      case ']':
        depth--;
        return (tokens[index - 1] === '{' || tokens[index - 1] === '[' ? '' : newline()) + token;
      case ',':
        return `,${newline()}`;
      case ':':
        return ': ';
      default:
        return token;
    }
  }).join('');
}

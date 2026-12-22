/** A command cut into words, so a line breaks between them; an address is the one word that may break inside. */
export function wordsOf(command: string): { text: string; whole: boolean }[] {
  return command.split(' ').map((text) => ({ text, whole: !text.includes('/') }))
}

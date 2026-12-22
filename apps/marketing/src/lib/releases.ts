import text from '../../../../CHANGELOG.md?raw'
import { parseChangelog } from './changelog'

/** Every release, newest first. */
export const RELEASES = parseChangelog(text)

export interface LibraryFileInfo {
	id: string;
	name: string;
	url: string;
	size?: number;
	mimeType?: string;
}

export interface LibraryPage {
	files: LibraryFileInfo[];
	total: number;
	limit: number;
	offset: number;
	has_more: boolean;
}

/**
 * Merges paginated library responses into a single file list.
 * Keeps the first occurrence of each id and preserves page/response order.
 */
export function mergeLibraryPages(pages: readonly LibraryPage[]): LibraryFileInfo[] {
	const merged = new Map<string, LibraryFileInfo>();
	for (const page of pages) {
		for (const file of page.files ?? []) {
			if (!merged.has(file.id)) merged.set(file.id, file);
		}
	}
	return Array.from(merged.values());
}

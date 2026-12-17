import { describe, expect, it } from 'vitest';
import { mergeLibraryPages, type LibraryPage } from './library';

function file(id: string) {
	return { id, name: `${id}.epub`, url: `/api/protected/files/user-1/${id}.epub` };
}

function page(offset: number, files: ReturnType<typeof file>[], has_more: boolean): LibraryPage {
	return {
		files,
		total: 250,
		limit: 100,
		offset,
		has_more
	};
}

describe('mergeLibraryPages', () => {
	it('merges pages in order', () => {
		const merged = mergeLibraryPages([
			page(0, [file('a'), file('b')], true),
			page(2, [file('c')], false)
		]);

		expect(merged.map((f) => f.id)).toEqual(['a', 'b', 'c']);
	});

	it('deduplicates repeated ids across and within pages, keeping the first', () => {
		const first = file('a');
		const duplicate = { ...file('a'), url: '/different' };

		const merged = mergeLibraryPages([
			page(0, [first, duplicate], true),
			page(2, [file('b'), first], false)
		]);

		expect(merged).toHaveLength(2);
		expect(merged[0]).toBe(first);
		expect(merged[1].id).toBe('b');
	});

	it('handles empty page lists and empty pages', () => {
		expect(mergeLibraryPages([])).toEqual([]);
		expect(mergeLibraryPages([page(0, [], false)])).toEqual([]);
	});
});

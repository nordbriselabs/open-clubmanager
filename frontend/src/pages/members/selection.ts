import type {GridRowId, GridRowSelectionModel} from '@mui/x-data-grid';

/**
 * Resolves a DataGrid selection model to the selected rows.
 *
 * Since MUI X v8 the model is either `include` (exactly the rows in `ids`) or
 * `exclude` (every row except those in `ids`); "select all" yields
 * `{type: 'exclude', ids: ∅}` unless the grid sets `disableRowSelectionExcludeModel`.
 * Both types are handled here as a safeguard.
 */
export function selectedFromModel<T extends { id: GridRowId }>(
    rows: readonly T[],
    model: GridRowSelectionModel,
): T[] {
    const included = model.type === 'include';
    return rows.filter(row => model.ids.has(row.id) === included);
}

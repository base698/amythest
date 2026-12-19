type Level = 'area' | 'project' | 'strand' | 'task'
export function childLevels(level: string): Level[]
export function statusText(column: string, active: number, blocked: number): string
export function atLevel<T extends {id: string; parent?: string; status?: string; level?: string}>(all: T[],owner:string,expanded:boolean,direct:boolean): T[]

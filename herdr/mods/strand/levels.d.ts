type Level = 'area' | 'project' | 'strand' | 'task'
export function childLevels(level: string): Level[]
export function restrictedParent<T extends {parent?: string; status?: string}>(byID: Map<string,T>, id?: string): T | undefined
export function restrictionText(n: {title: string; level: string; status: string}): string
export function statusText(column: string, active: number, blocked: number): string
export function atLevel<T extends {id: string; parent?: string; status?: string; level?: string}>(all: T[],owner:string,expanded:boolean,direct:boolean): T[]

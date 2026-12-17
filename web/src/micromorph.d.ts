declare module "micromorph" {
  export default function morph(fromNode: Node, toNode: Node): Promise<void> | void
}

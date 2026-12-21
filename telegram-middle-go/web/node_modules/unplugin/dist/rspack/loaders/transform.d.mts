import { LoaderContext } from "@rspack/core";
import { Buffer } from "node:buffer";
export declare const raw = true;
export default function transform(this: LoaderContext, source: string | Buffer, map: any): Promise<void>;
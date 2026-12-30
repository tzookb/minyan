import type { Attached } from "@/lib/transcript"

// Attachment is a file waiting to be sent. It is uploaded with the message.
export type Attachment = Attached & { blob: Blob }

const maxBytes = 20 * 2 ** 20 // the server's limit
const maxSide = 2000 // pixels; models scale larger images down anyway
const maxImageBytes = 3.5 * 2 ** 20

export async function readFile(file: File): Promise<Attachment> {
  const blob = file.type.startsWith("image/") ? await shrink(file) : file
  if (blob.size > maxBytes) throw new Error(`${file.name} is too large: files can be up to 20 MB.`)
  await blob.slice(0, 1).arrayBuffer().catch(() => {
    throw new Error(`${file.name} can't be read. Folders can't be attached.`)
  })
  return { name: file.name, blob, image: blob.type.startsWith("image/") ? URL.createObjectURL(blob) : undefined }
}

// shrink redraws an image that is too large, or in a format only this browser reads (HEIC in
// Safari), as a JPEG. An image the browser can't draw is left as it is.
async function shrink(file: File): Promise<Blob> {
  const bitmap = await createImageBitmap(file).catch(() => null)
  if (!bitmap) return file
  const scale = Math.min(1, maxSide / Math.max(bitmap.width, bitmap.height))
  const known = ["image/png", "image/jpeg", "image/gif", "image/webp"].includes(file.type)
  if (scale === 1 && known && file.size <= maxImageBytes) return file
  const canvas = document.createElement("canvas")
  canvas.width = Math.max(1, Math.round(bitmap.width * scale))
  canvas.height = Math.max(1, Math.round(bitmap.height * scale))
  const context = canvas.getContext("2d")!
  context.fillStyle = "white" // JPEG has no transparency
  context.fillRect(0, 0, canvas.width, canvas.height)
  context.drawImage(bitmap, 0, 0, canvas.width, canvas.height)
  return new Promise((resolve) => canvas.toBlob((b) => resolve(b ?? file), "image/jpeg", 0.9))
}

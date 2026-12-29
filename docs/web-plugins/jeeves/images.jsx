import { fitScale, imageTypes, refusal, sniffType } from './core.js';

const maxBytes = 1024 * 1024; // A screenshot of plain text is well below this.
let lastId = 0;

/** Redraws an image that is slow to load, as a PNG if possible because text stays sharpest. */
async function shrink(file, bitmap) {
  const { width, height } = bitmap;
  const scale = fitScale(width, height);
  // Redrawing would stop an animation.
  if (file.type === 'image/gif' || (scale === 1 && file.size <= maxBytes)) return file;
  const canvas = document.createElement('canvas');
  canvas.width = Math.max(1, Math.round(width * scale));
  canvas.height = Math.max(1, Math.round(height * scale));
  const context = canvas.getContext('2d');
  context.imageSmoothingQuality = 'high';
  context.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
  const encode = (type) => new Promise((resolve) => canvas.toBlob(resolve, type, 0.9));
  let best = await encode('image/png');
  if (!best || best.size > maxBytes) {
    // JPEG has no transparency, and would turn it black.
    context.globalCompositeOperation = 'destination-over';
    context.fillStyle = '#fff';
    context.fillRect(0, 0, canvas.width, canvas.height);
    best = await encode('image/jpeg');
  }
  if (!best) throw new Error('This browser could not shrink “' + file.name + '”.');
  return scale === 1 && file.size <= best.size ? file : best;
}

const readBase64 = (blob) =>
  new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(reader.result.split(',')[1]);
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(blob);
  });

/**
 * Turns a file into an image to send. This runs on plain HTTP too, so it cannot use anything
 * that browsers keep for secure pages.
 */
export async function prepareImage(file) {
  const refused = refusal(file);
  if (refused) throw new Error(refused);
  const bitmap = await createImageBitmap(file).catch(() => {
    throw new Error('“' + file.name + '” could not be read. It may be damaged.');
  });
  const data = await readBase64(await shrink(file, bitmap)).finally(() => bitmap.close());
  const type = sniffType(data);
  if (!type) throw new Error(refusal({ name: file.name }));
  lastId += 1;
  return { id: lastId, name: file.name, type, data };
}

/** Image files in a paste. Text beside one, such as its address, is left out. */
export const pastedImages = ({ clipboardData }) =>
  [...clipboardData.items]
    .filter(({ kind, type }) => kind === 'file' && type.startsWith('image/'))
    .map((item) => item.getAsFile())
    .filter(Boolean);

export function createImages(React, Icon) {
  const { useEffect, useRef, useState } = React;
  const sourceOf = ({ type, data }) => 'data:' + type + ';base64,' + data;

  /** Shows an image over the whole page. Clicking it switches between fitted and actual size. */
  function FullSize({ image, label, onClose }) {
    const dialog = useRef(null);
    const [actual, setActual] = useState(false);
    useEffect(() => dialog.current.showModal(), []);
    return (
      <dialog
        ref={dialog}
        className={'jeeves-full' + (actual ? ' is-actual' : '')}
        aria-label={label}
        onClose={onClose}
        onClick={({ target }) => {
          if (target === dialog.current) dialog.current.close();
        }}
        // Escape closes the image, not the panel as well.
        onKeyDown={(event) => event.key === 'Escape' && event.stopPropagation()}
      >
        <button
          type="button"
          aria-label="Close image"
          title="Close"
          onClick={() => dialog.current.close()}
        >
          <Icon name="close" />
        </button>
        <img src={sourceOf(image)} alt={label} onClick={() => setActual(!actual)} />
      </dialog>
    );
  }

  // Memoized because comparing large image data on every streamed word is slow.
  const Picture = React.memo(({ image }) => {
    const [open, setOpen] = useState(false);
    const label = image.name || (image.number ? 'Image ' + image.number : 'Image');
    return (
      <>
        <button
          type="button"
          className="jeeves-picture"
          aria-label={label + ': show at full size'}
          title={label + ': show at full size'}
          onClick={() => setOpen(true)}
        >
          <img src={sourceOf(image)} alt="" draggable={false} />
        </button>
        {open && <FullSize image={image} label={label} onClose={() => setOpen(false)} />}
      </>
    );
  });

  const Pictures = ({ images }) =>
    images.length > 0 && (
      <div className="jeeves-pictures">
        {images.map((image, index) => (
          <Picture key={index} image={image} />
        ))}
      </div>
    );

  /** What the draft will send, and why anything else will not be. */
  const Attached = ({ images, refused, remove }) => (
    <>
      {images.length > 0 && (
        <ul className="jeeves-attached" aria-label="Attached images">
          {images.map((image) => (
            <li key={image.id}>
              <Picture image={image} />
              <button
                type="button"
                className="composer-attachment-remove"
                aria-label={'Remove ' + (image.name || 'image')}
                title="Remove"
                onClick={() => remove(image)}
              >
                <Icon name="close" size={12} />
              </button>
            </li>
          ))}
        </ul>
      )}
      {refused && (
        <p className="jeeves-note is-error" role="alert">
          {refused}
        </p>
      )}
    </>
  );

  function AddImages({ add }) {
    const input = useRef(null);
    return (
      <>
        <input
          ref={input}
          type="file"
          accept={imageTypes.join()}
          multiple
          hidden
          onChange={({ target }) => {
            add([...target.files]);
            target.value = ''; // Choosing the same file again is a change.
          }}
        />
        <button
          type="button"
          className="composer-icon-button"
          aria-label="Add images"
          title="Add images"
          onClick={() => input.current.click()}
        >
          <Icon name="clip" size={16} />
        </button>
      </>
    );
  }

  return { AddImages, Attached, Pictures };
}

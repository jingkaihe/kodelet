import {
  encodeToFit,
  fitScale,
  imageTypes,
  isAnimated,
  isReady,
  maxImages,
  refusal,
  sniffType,
} from './core.js';

let lastId = 0;

/** Reads an image's width and height. Browsers do this without decoding its pixels. */
async function measure(file) {
  const image = new Image();
  image.src = URL.createObjectURL(file);
  try {
    await new Promise((resolve, reject) => {
      image.onload = resolve;
      image.onerror = reject;
    });
    return { width: image.naturalWidth, height: image.naturalHeight };
  } finally {
    URL.revokeObjectURL(image.src);
  }
}

function draw(bitmap, area, scale) {
  const canvas = document.createElement('canvas');
  canvas.width = Math.max(1, area.width * scale);
  canvas.height = Math.max(1, area.height * scale);
  const context = canvas.getContext('2d');
  context.imageSmoothingQuality = 'high';
  context.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
  // JPEG has no transparency, and would turn it black.
  context.globalCompositeOperation = 'destination-over';
  context.fillStyle = '#fff';
  return { canvas, context, scale };
}

function redraw(bitmap, area) {
  let drawn;
  return encodeToFit((scale, type, quality) => {
    if (drawn?.scale !== scale) drawn = draw(bitmap, area, scale);
    const { canvas, context } = drawn;
    if (type === 'image/jpeg') context.fillRect(0, 0, canvas.width, canvas.height);
    // Chrome's toBlob() waits for the page to be idle, which can take many seconds.
    const [, data] = canvas.toDataURL(type, quality).split(',');
    if (!data) throw new Error('This browser could not shrink an image.');
    return { data, size: data.length * 0.75 };
  });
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
  const { name, type, size } = file;
  const check = (facts) => {
    const refused = refusal({ name, ...facts });
    if (refused) throw new Error(refused);
  };
  const unreadable = () => {
    throw new Error('“' + name + '” may be damaged, or too large for this browser to open.');
  };
  check({ type, size });
  const { width, height } = await measure(file).catch(unreadable);
  check({ type, size, width, height });
  const canMove = type === 'image/gif' || type === 'image/webp';
  const moves = canMove && isAnimated(new Uint8Array(await file.arrayBuffer()));
  const scale = fitScale(width, height);
  const area = {
    width: Math.max(1, Math.round(width * scale)),
    height: Math.max(1, Math.round(height * scale)),
  };
  // This decodes the whole file, so it finds damage. Resizing here takes far less memory.
  const bitmap = await createImageBitmap(file, {
    resizeWidth: area.width,
    resizeHeight: area.height,
    resizeQuality: 'high',
  }).catch(unreadable);
  const redrawn = isReady({ size, width, height }, moves) ? null : redraw(bitmap, area);
  bitmap.close();
  const isSmaller = redrawn && (scale < 1 || redrawn.size < size);
  const data = isSmaller ? redrawn.data : await readBase64(file);
  check({ type: sniffType(data) });
  lastId += 1;
  // Models see only the first frame of any animation, so this loses nothing for them.
  const note =
    moves && isSmaller && '“' + name + '” is over 5 MB, so only its first frame will be sent.';
  return { id: lastId, name, type: sniffType(data), data, note };
}

/** Image files in a paste. Text beside one, such as its address, is left out. */
export const pastedImages = ({ clipboardData }) =>
  [...clipboardData.items]
    .filter(({ kind, type }) => kind === 'file' && type.startsWith('image/'))
    .map((item) => item.getAsFile())
    .filter(Boolean);

export function createImages(React, Icon, Ring) {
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
  const Attached = ({ images, preparing, refused, remove }) => (
    <>
      {images.length + preparing > 0 && (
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
          {Array.from({ length: Math.min(preparing, maxImages - images.length) }, (_, index) => (
            <li key={'preparing ' + index}>
              <output className="jeeves-preparing" aria-label="Preparing image">
                <Ring working />
              </output>
            </li>
          ))}
        </ul>
      )}
      {images.map(
        ({ id, note }) =>
          note && (
            <p key={id} className="jeeves-note">
              {note}
            </p>
          )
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

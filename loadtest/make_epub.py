#!/usr/bin/env python3
"""
Generate a minimal valid EPUB of a given size (in bytes).
Usage: python3 make_epub.py <output.epub> <size_in_bytes>
"""

import sys
import zipfile
import os

# Minimal EPUB structure (valid, ~2 KB base)
MIMETYPE = b"application/epub+zip"

CONTAINER_XML = b"""<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>"""

CONTENT_OPF = b"""<?xml version="1.0" encoding="UTF-8"?>
<package version="3.0" xmlns="http://www.idpf.org/2007/opf" unique-identifier="pub-id">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:identifier id="pub-id">test-book</dc:identifier>
    <dc:title>Test Book</dc:title>
    <dc:language>en</dc:language>
  </metadata>
  <manifest>
    <item id="content" href="content.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine>
    <itemref idref="content"/>
  </spine>
</package>"""

CONTENT_XHTML = b"""<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml">
<head><title>Test</title></head>
<body><p>Test content</p></body>
</html>"""

def make_epub(output_path, target_size):
    """Create a minimal valid EPUB padded to target_size."""
    if target_size < 1024:
        raise ValueError("Target size too small for a valid EPUB (min ~2 KB)")

    # First, create the base EPUB in memory to measure its size
    base_files = {
        "mimetype": MIMETYPE,
        "META-INF/container.xml": CONTAINER_XML,
        "OEBPS/content.opf": CONTENT_OPF,
        "OEBPS/content.xhtml": CONTENT_XHTML,
    }

    # Write to a temporary buffer to get base size
    import io
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, 'w', compression=zipfile.ZIP_STORED) as zf:
        # mimetype must be first and uncompressed
        zf.writestr("mimetype", MIMETYPE, compress_type=zipfile.ZIP_STORED)
        for name, content in base_files.items():
            if name != "mimetype":
                zf.writestr(name, content, compress_type=zipfile.ZIP_DEFLATED)
    base_size = buf.tell()

    if target_size < base_size:
        raise ValueError(f"Target size {target_size} < base EPUB size {base_size}")

    # Calculate padding needed
    padding_size = target_size - base_size

    # Create final EPUB with padding
    with zipfile.ZipFile(output_path, 'w', compression=zipfile.ZIP_DEFLATED) as zf:
        # mimetype first, uncompressed
        zf.writestr("mimetype", MIMETYPE, compress_type=zipfile.ZIP_STORED)
        zf.writestr("META-INF/container.xml", CONTAINER_XML)
        zf.writestr("OEBPS/content.opf", CONTENT_OPF)
        zf.writestr("OEBPS/content.xhtml", CONTENT_XHTML)
        # Add padding as a dummy file
        if padding_size > 0:
            zf.writestr("OEBPS/padding.bin", os.urandom(padding_size))

    actual_size = os.path.getsize(output_path)
    print(f"Created {output_path}: {actual_size} bytes (target: {target_size})")


if __name__ == "__main__":
    if len(sys.argv) != 3:
        print(__doc__)
        sys.exit(1)
    output_path = sys.argv[1]
    target_size = int(sys.argv[2])
    make_epub(output_path, target_size)
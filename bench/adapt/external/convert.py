# Converts one old Office file to Office Open XML with a converter that needs no LibreOffice, for the correctness
# runs of bench/compare (./README.md, 候选与选择): python -I convert.py TOOL IN OUT, with office-oxide==0.1.17 or
# msdoc2docx==0.36.7, msxls2xlsx==0.1.2 and ppt2pptx==0.4.2 installed (uv run --with).
import subprocess
import sys

tool, src, dst = sys.argv[1:4]
if tool == "office_oxide":
    import office_oxide

    with office_oxide.Document.open(src) as doc:
        doc.save_as(dst)
else:
    # HuiTurn's three commands, one per binary format (msdoc2docx 0.36.7, msxls2xlsx 0.1.2, ppt2pptx 0.4.2 --help).
    cmd = {"doc": "doc2docx", "xls": "xls2xlsx", "ppt": "ppt2pptx"}[src.rsplit(".", 1)[-1]]
    subprocess.run([cmd, src, "-o", dst], check=True, capture_output=True)

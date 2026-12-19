// Writes the texts of tests/sources/poi.json for one file of tests/files: java -cp <the jars> Extract.java FILE [PASSWORD],
// with Apache POI 6.0.1's poi and poi-scratchpad jars and their dependencies (commons-codec 1.23.0,
// commons-collections4 4.6.0, commons-math3 3.6.1, commons-io 2.22.0, SparseBitSet 1.3, log4j-api 2.26.1) from Maven
// Central, on OpenJDK 25. It prints a JSON array of the file's lines of text.
import java.io.*;
import java.util.*;
import org.apache.poi.hwpf.HWPFDocument;
import org.apache.poi.hwpf.extractor.WordExtractor;
import org.apache.poi.hssf.usermodel.*;
import org.apache.poi.ss.usermodel.*;
import org.apache.poi.hslf.usermodel.*;
import org.apache.poi.sl.extractor.SlideShowExtractor;
import org.apache.poi.hssf.record.crypto.Biff8EncryptionKey;

public class Extract {
  static String esc(String s){ StringBuilder b=new StringBuilder("\""); for(char c: s.toCharArray()){ if(c=='"'||c=='\\') b.append('\\').append(c); else if(c<0x20) b.append(String.format("\\u%04x",(int)c)); else b.append(c);} return b.append('"').toString(); }
  public static void main(String[] a) throws Exception {
    String file=a[0]; String pw = a.length>1? a[1]: null;
    if (pw!=null) Biff8EncryptionKey.setCurrentUserPassword(pw);
    List<String> out=new ArrayList<>();
    try (InputStream in=new FileInputStream(file)) {
      if (file.endsWith(".doc")) {
        try (WordExtractor w=new WordExtractor(new HWPFDocument(in))) { for (String p: w.getParagraphText()) out.add(WordExtractor.stripFields(p)); }
      } else if (file.endsWith(".xls")) {
        try (HSSFWorkbook wb=new HSSFWorkbook(in)) { for (Sheet s: wb) { out.add(s.getSheetName()); for (Row r: s) for (Cell c: r) if (c.getCellType()==CellType.STRING) out.add(c.getStringCellValue()); } }
      } else if (file.endsWith(".ppt")) {
        try (HSLFSlideShow ss=new HSLFSlideShow(in); SlideShowExtractor<?,?> x=new SlideShowExtractor<>(ss)) { out.add(x.getText()); }
      }
    }
    StringBuilder b=new StringBuilder("[");
    boolean first=true;
    for (String t: out) for (String line: t.split("[\\r\\n\\u000b\\u000c\\u0007]")) { line=line.strip(); if (line.length()<2) continue; if(!first) b.append(","); first=false; b.append(esc(line)); }
    System.out.println(b.append("]"));
  }
}

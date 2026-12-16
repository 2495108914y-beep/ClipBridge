package app.clipbridge;

import java.util.Locale;

/** Immutable, display-only. A token permits cancelling precisely the displayed flow.
 * No Uri, socket, credentials or path are retained after completion. */
final class FileProgress {
    static final int PREPARE=-1, WAIT=0, STREAM=1, SAVE=2, FLUSH=3, DONE=4, ERROR=5;
    final boolean receiving;
    final Object token;
    final String name, status;
    final long total, transferred, copied;
    final int phase, percent;

    FileProgress(boolean rx, Object token, String name, long size, long bytes, long copied, int stage, String status) {
        this.receiving=rx;
        this.phase=stage;
        this.status=status;
        this.total=size;
        this.transferred=Math.max(0L,Math.min(size,bytes));
        this.copied=Math.max(0L,Math.min(size,copied));
        this.token=stage>=FLUSH?null:token;
        this.name=stage>=DONE?"":name;
        // Terminal success is signalled only by file_done or successful local close.
        percent=stage==DONE?100:Math.min(99,FileWire.percent(transferred,total));
    }
    boolean active(){ return phase<DONE; }
    boolean busy(){ return phase==PREPARE || phase==WAIT; }
    boolean hasPercent(){ return !busy() && phase!=ERROR; }
    String counter() {
        if(total<0 || phase==ERROR) return "";
        if(phase==WAIT || phase==PREPARE) return size(total);
        if(receiving && (phase==SAVE || phase==FLUSH)) return "本机已写入 "+size(copied)+" / "+size(total);
        return size(transferred)+" / "+size(total);
    }
    String compact() {
        if(!hasPercent() || phase==SAVE || phase==FLUSH) return status;
        return status+" "+percent+"%";
    }
    static String size(long bytes) {
        if(bytes<1024) return bytes+" B";
        double count=bytes;
        String[] unit={"B","KiB","MiB","GiB","TiB","PiB","EiB"};
        int u=0;
        while(count>=1024 && u+1<unit.length) {count/=1024;u++;}
        return String.format(Locale.ROOT,u==1?"%.1f %s":"%.2f %s",count,unit[u]);
    }
}

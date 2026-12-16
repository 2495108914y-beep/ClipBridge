package app.clipbridge;

import java.util.Random;
import java.math.BigInteger;

/** Host JVM, synthetic byte counters only; no device, network, credentials, or user files. */
public final class FileProgressCheck {
    static void check(boolean ok) {
        if(!ok) throw new AssertionError("progress invariant");
    }
    static FileProgress make(boolean rx, int phase,long size,long moved) {
        return new FileProgress(rx,new Object(),"synthetic.bin",size,moved,0,phase,"状态");
    }
    public static void main(String[] args) {
        Random r=new Random(10803L);
        for(boolean rx:new boolean[]{true,false}) {
            FileProgress waiting=make(rx,FileProgress.WAIT,19,0);
            check(waiting.busy() && waiting.active() && !waiting.hasPercent());
            FileProgress preparing=make(rx,FileProgress.PREPARE,-1,0);
            check(preparing.busy() && preparing.counter().isEmpty());
            for(long size:new long[]{0,1,101,FileWire.MAX_SIZE,FileWire.MAX_SIZE+1,Long.MAX_VALUE}) {
                FileProgress done=make(rx,FileProgress.DONE,size,size);
                check(done.percent==100 && done.name.isEmpty() && done.token==null && !done.active());
                FileProgress error=make(rx,FileProgress.ERROR,size,size);
                check(error.percent<100 && !error.hasPercent() && !error.active() && error.token==null);
                for(int stage=FileProgress.STREAM;stage<=FileProgress.FLUSH;stage++) {
                    FileProgress p=make(rx,stage,size,size);
                    check(p.percent<100 && p.percent==(size==0?0:99));
                    check(p.token==null?stage==FileProgress.FLUSH:stage<FileProgress.FLUSH);
                    check(!p.counter().isEmpty());
                }
            }
            for(int i=0;i<4096;i++) {
                long total=Math.max(1L,r.nextLong()&Long.MAX_VALUE);
                long bytes=(r.nextLong()&Long.MAX_VALUE)%total;
                int expected=BigInteger.valueOf(bytes).multiply(BigInteger.valueOf(100)).divide(BigInteger.valueOf(total)).intValue();
                check(make(rx,FileProgress.STREAM,total,bytes).percent==expected);
            }
        }
        System.out.println("PASS transfer progress: both directions, staged save, error, zero, >2 GiB, 8192 mixed counters");
    }
}

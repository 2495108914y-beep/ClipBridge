package app.clipbridge;

import java.io.*;
import java.nio.charset.StandardCharsets;
import java.util.Base64;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.regex.Pattern;
import org.json.*;

/** Bounded, portable file message validation. No filesystem or Android dependencies. */
public final class FileWire {
    public static final long LEGACY_MAX_SIZE=128L<<20;
    /** Compatibility ceiling for digest-capable V2, and all VPN/relay connections. */
    public static final long MAX_SIZE=2L<<30;
    /** LAN large-file extension; only signed 64-bit representation limits this. */
    public static final long LAN_LIMIT=Long.MAX_VALUE;
    public static final int CHUNK=24576;
    private static final Pattern ID=Pattern.compile("[0-9a-f]{32}");
    private FileWire(){}
    public static boolean validId(String id) { return id!=null && ID.matcher(id).matches(); }
    public static boolean validName(String name) {
        if(name==null || name.isEmpty() || name.length()>255 || name.trim().isEmpty()
            || ".".equals(name) || "..".equals(name)
            || !StandardCharsets.UTF_8.newEncoder().canEncode(name)
            || name.getBytes(StandardCharsets.UTF_8).length>255) return false;
        boolean printable=false;
        for(int i=0;i<name.length();) {
            int cp=name.codePointAt(i);
            if(cp=='/' || cp=='\\' || Character.isISOControl(cp)
                || (Character.getType(cp)==Character.FORMAT && cp!=0x200d)) return false;
            if(!Character.isWhitespace(cp) && !Character.isSpaceChar(cp) && cp!=0x200d) printable=true;
            i+=Character.charCount(cp);
        }
        return printable;
    }
    public static MessageDigest digest() {
        try { return MessageDigest.getInstance("SHA-256"); }
        catch(NoSuchAlgorithmException impossible) { throw new IllegalStateException(impossible); }
    }
    public static String digestHex(MessageDigest digest) {
        char[] hex="0123456789abcdef".toCharArray();
        StringBuilder out=new StringBuilder(64);
        for(byte b:digest.digest()) out.append(hex[(b>>4)&15]).append(hex[b&15]);
        return out.toString();
    }
    static boolean sizeAllowed(long size,long limit) { return size>=0 && size<=limit; }
    // Divide available bytes rather than summing potentially unrepresentable
    // multiples of a peer-supplied file size.
    static boolean hasSpace(long size,long available,int copies,long spare) {
        return size>=0 && spare>=0 && available>=spare && copies>0 && size<=(available-spare)/copies;
    }
    static int percent(long done,long size) {
        if(done<=0 || size<=0) return 0;
        if(done>=size) return 100;
        long q=size/100, r=size%100;
        int low=0, high=100;
        // Find floor(100*done/size) without risking overflow or rounding up.
        while(high-low>1) {
            int p=(low+high)/2;
            long need=q*p+(r*p+99)/100;
            if(done>=need) low=p; else high=p;
        }
        return low;
    }
    public static final class Offer {
        public final String id,name;
        public final long size;
        public Offer(String id,String name,long size) { this(id,name,size,MAX_SIZE); }
        public Offer(String id,String name,long size,long limit) {
            if(!validId(id) || !validName(name) || !sizeAllowed(size,limit)) throw new IllegalArgumentException("Invalid file offer");
            this.id=id; this.name=name; this.size=size;
        }
        public static Offer parse(JSONObject o) throws JSONException { return parse(o,MAX_SIZE); }
        public static Offer parse(JSONObject o,long limit) throws JSONException {
            Object n=o.opt("size");
            if(!(n instanceof Integer || n instanceof Long) || !(o.opt("name") instanceof String) || !(o.opt("id") instanceof String))
                throw new IllegalArgumentException("Invalid file metadata");
            return new Offer(o.getString("id"),o.getString("name"),((Number)n).longValue(),limit);
        }
        public JSONObject message() throws JSONException {
            return signal("file_offer",id).put("name",name).put("size",size);
        }
    }
    public static JSONObject signal(String type,String id) throws JSONException {
        if(!validId(id)) throw new IllegalArgumentException("Invalid file id");
        return new JSONObject().put("t",type).put("id",id);
    }
    public static JSONObject chunk(String id,byte[] data,int n) throws JSONException {
        if(n<1 || n>CHUNK || n>data.length) throw new IllegalArgumentException("Invalid chunk size");
        byte[] bytes=n==data.length?data:java.util.Arrays.copyOf(data,n);
        return signal("file_chunk",id).put("data",Base64.getEncoder().encodeToString(bytes));
    }
    public static byte[] decode(JSONObject frame) throws JSONException {
        Object raw=frame.opt("data");
        if(!(raw instanceof String)) throw new IllegalArgumentException("Invalid chunk data");
        String s=(String)raw;
        int n=s.length();
        if(n<4 || n>(CHUNK/3)*4 || n%4!=0) throw new IllegalArgumentException("Invalid chunk length");
        byte[] bytes=Base64.getDecoder().decode(s);
        if(bytes.length<1 || bytes.length>CHUNK || !Base64.getEncoder().encodeToString(bytes).equals(s))
            throw new IllegalArgumentException("Noncanonical base64");
        return bytes;
    }
    public static final class Receiver {
        private final OutputStream out;
        private final MessageDigest hash=digest();
        private long remaining;
        private boolean closed;
        public Receiver(long expected,OutputStream out) { this(expected,out,MAX_SIZE); }
        public Receiver(long expected,OutputStream out,long limit) {
            if(!sizeAllowed(expected,limit)) throw new IllegalArgumentException();
            remaining=expected; this.out=out;
        }
        public long remaining() { return remaining; }
        public void add(byte[] b) throws IOException {
            if(closed || b.length<1 || b.length>CHUNK || b.length>remaining) throw new IOException("Unexpected file length");
            out.write(b); hash.update(b); remaining-=b.length;
        }
        private void complete(boolean verify,String expectedSha256) throws IOException {
            if(closed || remaining!=0) throw new IOException("Incomplete file");
            closed=true;
            if(verify && !digestHex(hash).equals(expectedSha256))
                throw new IOException("SHA-256 mismatch");
            out.flush();
        }
        /** Only V1 peers may omit the end-of-file digest. */
        public void finish() throws IOException { complete(false,null); }
        public void finish(String expectedSha256) throws IOException { complete(true,expectedSha256); }
    }
}

package app.clipbridge;

import android.content.*;
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.interfaces.ECPublicKey;
import app.clipbridge.update.ClipBridgeUpdate;

/** Build-time publisher trust; a local mirror can only change the transport endpoint. */
final class UpdateConfiguration {
    private static final byte[] EMPTY_DIGEST=new byte[32];
    final ClipBridgeUpdate.Source source;
    private final SharedPreferences floors;
    private final String scope,officialBase;
    private final ECPublicKey publisher;
    private UpdateConfiguration(ClipBridgeUpdate.Source src,SharedPreferences prefs,String id,String official,ECPublicKey key){
        source=src;floors=prefs;scope=id;officialBase=official;publisher=key;
    }
    ClipBridgeUpdate.RoutedSource routed(String mirror,boolean prefer)throws Exception {
        return new ClipBridgeUpdate.RoutedSource(officialBase,mirror,"android",publisher,prefer);
    }
    String validateMirror(String raw)throws Exception {
        String endpoint=ClipBridgeUpdate.normalizeMirrorChoice(raw);
        // Validates that the normalized mirror is distinct from the official
        // source. Constructors perform only local validation.
        routed(endpoint,true);
        return endpoint;
    }
    private static byte[] asset(Context c,String name,int cap)throws IOException {
        try(InputStream in=c.getAssets().open(name); ByteArrayOutputStream out=new ByteArrayOutputStream()){
            byte[] b=new byte[256];int n;
            while((n=in.read(b))!=-1) {
                if(n==0 || out.size()+n>cap) throw new IOException("Invalid pinned source asset");
                out.write(b,0,n);
            }
            return out.toByteArray();
        }
    }
    static UpdateConfiguration load(Context c)throws Exception {
        String[] files=c.getAssets().list("");
        if(files==null || !java.util.Arrays.asList(files).contains("clipbridge-update-origin.txt") ||
           !java.util.Arrays.asList(files).contains("clipbridge-update-public.pem")) return null;
        byte[] originBytes,pem;
        try {
            originBytes=asset(c,"clipbridge-update-origin.txt",385);
            pem=asset(c,"clipbridge-update-public.pem",2048);
        } catch(FileNotFoundException noSource) {return null;}
        String origin=new String(originBytes,StandardCharsets.US_ASCII).trim();
        if(origin.isEmpty() || pem.length==0)return null;
        if(!origin.matches("https://[A-Za-z0-9][A-Za-z0-9./:_-]{2,383}"))
            throw new IOException("Invalid update origin");
        ECPublicKey key=ClipBridgeUpdate.parsePublicPem(pem);
        ClipBridgeUpdate.Source source=new ClipBridgeUpdate.Source(origin,"android",key);
        MessageDigest id=MessageDigest.getInstance("SHA-256");
        id.update(origin.getBytes(StandardCharsets.US_ASCII));id.update((byte)0);
        String scope=Wire.hex(id.digest(key.getEncoded()));
        return new UpdateConfiguration(source,c.getSharedPreferences("trusted-update-floor-v1",Context.MODE_PRIVATE),scope,origin,key);
    }
    ClipBridgeUpdate.Floor floor()throws IOException {
        long seen=floors.getLong(scope+".build",0L);
        if(seen==0)return new ClipBridgeUpdate.Floor(0,EMPTY_DIGEST);
        String digest=floors.getString(scope+".sha256","");
        return new ClipBridgeUpdate.Floor(seen,ClipBridgeUpdate.unhex(digest));
    }
    void record(ClipBridgeUpdate.Manifest m)throws IOException {
        if(!floors.edit().putLong(scope+".build",m.build).putString(scope+".sha256",m.hashHex()).commit())
            throw new IOException("Update rollback tracking unavailable");
    }
}

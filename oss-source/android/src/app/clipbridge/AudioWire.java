package app.clipbridge;

import java.io.*;
import java.security.GeneralSecurityException;
import java.nio.charset.StandardCharsets;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import java.util.Arrays;
import java.util.Base64;
import javax.net.ssl.SSLSocket;

/** Pinned TLS audio channel, same paired identity; no platform or audio dependencies. */
public final class AudioWire {
    public static final int PORT=Wire.AUDIO_PORT, FRAME_CAP=19200;
    private static final int PCM1=0x50434d31;
    private AudioWire(){}

    public static SSLSocket open(Wire.Peer peer) throws GeneralSecurityException,IOException {
        return Wire.openPinned(peer,PORT);
    }
    static SSLSocket open(Wire.Peer peer,java.util.function.Consumer<SSLSocket> prepared) throws GeneralSecurityException,IOException {
        return Wire.openPinned(peer,PORT,prepared);
    }
    public static void authenticate(SSLSocket socket,Wire.Peer peer) throws IOException {
        authenticate(socket,peer,null);
    }
    public static void authenticate(SSLSocket socket,Wire.Peer peer,String proofId) throws IOException {
        socket.setSoTimeout(10000);
        sendCredentials(socket.getOutputStream(),peer.key,proofId);
    }
    public static void sendCredentials(OutputStream out,String base64url) throws IOException {
        sendCredentials(out,base64url,null);
    }
    public static void sendCredentials(OutputStream out,String base64url,String proofId) throws IOException {
        byte[] key;
        try { key=Base64.getUrlDecoder().decode(base64url); }
        catch(IllegalArgumentException e) { throw new IOException("Invalid pairing key"); }
        byte[] hello=new byte[36];
        byte[] proof=null;
        try {
            if(key.length!=32) throw new IOException("Invalid pairing key");
            if(proofId!=null)proof=autoProof(key,proofId);
            hello[0]='C'; hello[1]='B'; hello[2]='A'; hello[3]='1';
            System.arraycopy(proof==null?key:proof,0,hello,4,key.length);
            out.write(hello); out.flush();
        } finally {
            Arrays.fill(key,(byte)0);Arrays.fill(hello,(byte)0);
            if(proof!=null)Arrays.fill(proof,(byte)0);
        }
    }
    private static byte[] autoProof(byte[] key,String id)throws IOException {
        if(!id.matches("[a-f0-9]{32}"))throw new IOException("Invalid audio request ID");
        byte[] nonce=new byte[16];
        try {
            for(int i=0;i<nonce.length;i++)nonce[i]=(byte)Integer.parseInt(id.substring(2*i,2*i+2),16);
            Mac mac=Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(key,"HmacSHA256"));
            mac.update("ClipBridge-Audio-Auto-v1".getBytes(StandardCharsets.US_ASCII));
            mac.update((byte)0);
            return mac.doFinal(nonce);
        } catch(GeneralSecurityException e){throw new IOException("Audio request proof not available",e);}
        finally {Arrays.fill(nonce,(byte)0);}
    }
    public static int readRate(DataInputStream in) throws IOException {
        if(in.readInt()!=PCM1) throw new IOException("Invalid audio version");
        int rate=in.readInt();
        if(rate!=44100 && rate!=48000 && rate!=96000) throw new IOException("Invalid sample rate");
        return rate;
    }
    public static int readFrame(DataInputStream in,byte[] frame) throws IOException {
        int n=in.readInt();
        if(n<0 || n>FRAME_CAP || (n&3)!=0 || n>frame.length) throw new IOException("Invalid PCM frame size");
        if(n>0) in.readFully(frame,0,n);
        return n;
    }
    public static boolean hasSignal(byte[] pcm,int offset,int length) {
        for(int i=offset;i<offset+length;i++) if(pcm[i]!=0) return true;
        return false;
    }
    public static void playbackReady(OutputStream out) throws IOException {
        out.write(2); out.flush();
    }
    public static void heartbeat(OutputStream out) throws IOException {
        out.write(1); out.flush();
    }
}

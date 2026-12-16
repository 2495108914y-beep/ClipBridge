package app.clipbridge;

import java.security.SecureRandom;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import java.util.regex.Pattern;
import org.json.JSONException;
import org.json.JSONObject;

/** Bounded one-shot startup acknowledgment on the already authenticated control connection. */
final class AudioControl {
    static final String START="audio_start", CANCEL="audio_cancel",
                        PREPARED="audio_prepared", DENIED="audio_denied";
    private static final Pattern ID=Pattern.compile("[a-f0-9]{32}");
    private static final SecureRandom RNG=new SecureRandom();
    static boolean replyType(String kind) {return PREPARED.equals(kind)||DENIED.equals(kind);}
    static JSONObject request(String kind,String id)throws JSONException {
        if((!START.equals(kind)&&!CANCEL.equals(kind)) || id==null || !ID.matcher(id).matches())
            throw new IllegalArgumentException("Audio request");
        return new JSONObject().put("t",kind).put("id",id);
    }
    enum Result { WAITING, PREPARED, PREPARED_WITH_PROOF, DENIED, UNSUPPORTED, EXPIRED, CANCELLED }
    static final class Attempt {
        final String id;
        private final long deadline;
        private final CountDownLatch finished=new CountDownLatch(1);
        private final AtomicReference<Result> result=new AtomicReference<>(Result.WAITING);
        Attempt(){this(randomId(),8_000);}
        Attempt(String id,long millis){
            if(id==null||!ID.matcher(id).matches()||millis<1||millis>8_000)throw new IllegalArgumentException();
            this.id=id;
            deadline=System.nanoTime()+TimeUnit.MILLISECONDS.toNanos(millis);
        }
        private static String randomId(){
            byte[] random=new byte[16];RNG.nextBytes(random);return Wire.hex(random);
        }
        boolean reply(JSONObject input){
            String kind=input.optString("t");
            if(!replyType(kind)||!(input.opt("id") instanceof String)||!id.equals(input.opt("id")))
                return false;
            if(deadline-System.nanoTime()<=0){finish(Result.EXPIRED);return false;}
            if(DENIED.equals(kind))return finish(Result.DENIED);
            if(!input.has("audioProof"))return finish(Result.PREPARED);
            Object proof=input.opt("audioProof");
            return finish(Integer.valueOf(1).equals(proof)||Long.valueOf(1L).equals(proof)?
                          Result.PREPARED_WITH_PROOF:Result.UNSUPPORTED);
        }
        private boolean finish(Result value){
            if(!result.compareAndSet(Result.WAITING,value))return false;
            finished.countDown();
            return true;
        }
        Result await() throws InterruptedException {
            long remaining=deadline-System.nanoTime();
            if(remaining>0)finished.await(remaining,TimeUnit.NANOSECONDS);
            finish(Result.EXPIRED);
            return result.get();
        }
        void cancel(){finish(Result.CANCELLED);}
    }
    private AudioControl(){}
}
